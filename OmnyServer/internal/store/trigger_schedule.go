package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger/expression"
)

type TriggerCheck struct {
	ID            uint64
	Name          string
	Opened        model.Problem
	Recovered     uint64
	Reason        string
	Lag           time.Duration
	ClockRollback time.Duration
	evaluated     time.Time
}

func (p *Postgres) SeedTriggers(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `WITH progress AS (
 SELECT cursor_id,last_id FROM trigger_backfill WHERE cursor_id<last_id FOR UPDATE SKIP LOCKED
 ), batch AS MATERIALIZED (
 SELECT triggerid,status,templateid,discovery_suspended FROM triggers,progress WHERE triggerid>cursor_id AND triggerid<=last_id ORDER BY triggerid LIMIT 128 FOR SHARE OF triggers
 ), seeded AS (
 INSERT INTO trigger_schedule(triggerid,due_clock)
 SELECT triggerid,0 FROM batch WHERE status=0 AND templateid IS NULL AND NOT discovery_suspended ON CONFLICT DO NOTHING
 ) UPDATE trigger_backfill b SET cursor_id=coalesce((SELECT max(triggerid) FROM batch),b.last_id) FROM progress`)
	return err
}

// ID zero claims the earliest deadline. The trigger row is the ownership
// token: no decision or acknowledgement can outlive its transaction.
func (p *Postgres) CheckTrigger(parent context.Context, id uint64, clock func() time.Time, visited ...uint64) (TriggerCheck, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var version string
	c := TriggerCheck{ID: id}
	var failure error
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout='1s'; SET LOCAL statement_timeout='4s'"); err != nil {
			return err
		}
		if id == 0 {
			var err error
			version, err = c.claimDue(ctx, tx, clock(), visited)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			id = c.ID
		}
		var source string
		var priority int
		var active bool
		err := tx.QueryRow(ctx, "SELECT expression,description,priority,status=0 AND templateid IS NULL AND NOT discovery_suspended FROM triggers WHERE triggerid=$1 FOR UPDATE", id).Scan(&source, &c.Name, &priority, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		node, parseErr := expression.Parse(source)
		if active && parseErr != nil {
			c.Reason = "invalid_rule"
			return c.schedule(ctx, tx, time.Time{})
		}
		var refs []expression.FuncNode
		if active {
			refs = expression.CollectFuncs(node)
		}
		if !expression.Scheduled(refs) {
			_, err = tx.Exec(ctx, "DELETE FROM trigger_schedule WHERE triggerid=$1", id)
			return err
		}
		failure = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error {
			return c.evaluate(ctx, inner, node, refs, priority, clock)
		})
		if failure == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.Opened = model.Problem{}
		c.Recovered = 0
		if errors.Is(failure, ErrTriggerConfig) {
			c.Reason = "missing_item"
			failure = nil
			return c.schedule(ctx, tx, clock().Add(time.Minute))
		}
		c.Reason = "retry"
		now := clock()
		_, err = tx.Exec(ctx, `INSERT INTO trigger_schedule(triggerid,due_clock,due_ns,failures,reason) VALUES($1,$2::bigint+1,(random()*999999999)::int,1,'retry')
 ON CONFLICT(triggerid) DO UPDATE SET failures=least(trigger_schedule.failures+1,7),
 due_clock=$2::bigint+(1<<least(trigger_schedule.failures,6)),due_ns=excluded.due_ns,reason='retry'`, id, now.Unix())
		return err
	})
	if err != nil {
		return p.failedTrigger(parent, c, version, clock, err, ctx.Err())
	}
	return c, failure
}

func (c *TriggerCheck) claimDue(ctx context.Context, tx pgx.Tx, now time.Time, visited []uint64) (string, error) {
	err := tx.QueryRow(ctx, `SELECT t.triggerid FROM trigger_schedule s JOIN triggers t USING(triggerid)
 WHERE (due_clock,due_ns)<=($1,$2) AND NOT (s.triggerid=ANY(coalesce($3::bigint[],'{}')))
 ORDER BY due_clock,due_ns,s.triggerid LIMIT 1 FOR UPDATE OF t SKIP LOCKED`,
		now.Unix(), now.Nanosecond(), visited).Scan(&c.ID)
	if err != nil {
		return "", err
	}
	// A writer may have moved the deadline since the claim statement started.
	var sec int64
	var ns int
	var version string
	err = tx.QueryRow(ctx, `SELECT due_clock,due_ns,xmin::text FROM trigger_schedule
 WHERE triggerid=$1 AND (due_clock,due_ns)<=($2,$3)`, c.ID, now.Unix(), now.Nanosecond()).Scan(&sec, &ns, &version)
	if err == nil && sec != 0 {
		c.Lag = now.Sub(time.Unix(sec, int64(ns)))
	}
	return version, err
}

func (p *Postgres) failedTrigger(parent context.Context, c TriggerCheck, version string, clock func() time.Time, err, attemptErr error) (TriggerCheck, error) {
	// Cancellation during COMMIT may lose the response. Sequence IDs are
	// unique per attempted transition. Only publish a confirmed event.
	eventID := c.Opened.EventID
	if eventID == 0 {
		eventID = c.Recovered
	}
	if eventID != 0 {
		read, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
		defer cancel()
		var committed bool
		check := p.pool.QueryRow(read, "SELECT EXISTS(SELECT FROM events WHERE eventid=$1 AND objectid=$2)", eventID, c.ID).Scan(&committed)
		if check == nil && committed {
			return c, nil
		}
		err = errors.Join(err, check)
	}
	c.Opened = model.Problem{}
	c.Recovered = 0
	c.Reason = "transaction_error"
	if parent.Err() != nil {
		return c, parent.Err()
	}
	if errors.Is(attemptErr, context.DeadlineExceeded) {
		c.Reason = "deadline"
		if !errors.Is(err, context.DeadlineExceeded) {
			err = errors.Join(context.DeadlineExceeded, err)
		}
		if version != "" {
			// The failed transaction no longer owns the trigger. xmin identifies
			// exactly the schedule row version we observed before the rollback.
			retry, stop := context.WithTimeout(parent, time.Second)
			defer stop()
			_, retryErr := p.pool.Exec(retry, `UPDATE trigger_schedule SET
    failures=least(failures+1,7),reason='deadline',
    due_clock=$2::bigint+(1<<least(failures,6)),due_ns=(random()*999999999)::int
    WHERE triggerid=$1 AND xmin::text=$3`, c.ID, clock().Unix(), version)
			err = errors.Join(err, retryErr)
		}
	}
	return c, err
}

func (c *TriggerCheck) schedule(ctx context.Context, tx pgx.Tx, next time.Time) error {
	var sec *int64
	if !next.IsZero() {
		s := next.Unix()
		sec = &s
	}
	var evaluated *int64
	if !c.evaluated.IsZero() {
		s := c.evaluated.Unix()
		evaluated = &s
	}
	_, err := tx.Exec(ctx, `INSERT INTO trigger_schedule AS s
 (triggerid,due_clock,due_ns,reason,evaluated_clock,evaluated_ns)
 VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(triggerid) DO UPDATE SET due_clock=$2,due_ns=$3,reason=$4,failures=0,
 evaluated_clock=coalesce($5,s.evaluated_clock),
 evaluated_ns=CASE WHEN $5 IS NULL THEN s.evaluated_ns ELSE $6 END`,
		c.ID, sec, next.Nanosecond(), c.Reason, evaluated, c.evaluated.Nanosecond())
	return err
}

func (c *TriggerCheck) evaluate(ctx context.Context, tx pgx.Tx, node expression.Node, refs []expression.FuncNode, priority int, clock func() time.Time) error {
	// This separate statement sees the previous owner's commit even after
	// waiting for its trigger row lock. An unseeded rule has no lower bound.
	var locked bool
	var sec *int64
	var ns *int
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1::bigint),s.evaluated_clock,s.evaluated_ns
 FROM (VALUES ($1::bigint)) t(triggerid) LEFT JOIN trigger_schedule s USING(triggerid)`, c.ID).Scan(&locked, &sec, &ns); err != nil {
		return err
	}
	if !locked {
		return ErrConflict
	}
	links, err := bindTrigger(ctx, tx, c.ID, refs)
	if err != nil {
		return err
	}
	at := clock()
	if !links.enabled {
		c.Reason = "disabled_item"
		return c.schedule(ctx, tx, at.Add(time.Minute))
	}
	if sec != nil {
		previous := time.Unix(*sec, int64(*ns))
		if at.Before(previous) {
			c.ClockRollback = previous.Sub(at)
			at = previous
		}
	}
	r := readings{values: make(map[expressionKey]observation)}
	for i, ref := range refs {
		if err := r.read(ctx, tx, links.items[i], ref, at); err != nil {
			return err
		}
	}
	c.evaluated = at
	value, err := node.Eval(&r)
	if err != nil {
		c.Reason = "evaluation_error"
		if errors.Is(err, expression.ErrNoData) {
			c.Reason = "no_data"
		}
		return c.schedule(ctx, tx, r.next)
	}
	state, err := triggerState(ctx, tx, c.ID)
	if err != nil {
		return err
	}
	switch {
	case value != 0 && state.OpeningID == 0:
		c.Opened, err = openProblem(ctx, tx, model.Problem{ObjectID: c.ID, Name: c.Name, Severity: priority, Clock: at.Unix()}, state.Version, at.Nanosecond())
		if err == nil && c.Opened.EventID != 0 {
			_, _, err = (AlertQueries{tx}).ProblemHost(ctx, c.Opened.EventID, c.ID)
		}
	case value == 0 && state.OpeningID != 0:
		c.Recovered, err = closeProblem(ctx, tx, c.ID, state.OpeningID, at.Unix(), at.Nanosecond())
	}
	if err != nil {
		return err
	}
	return c.schedule(ctx, tx, r.next)
}
