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
	ID        uint64
	Name      string
	Opened    model.Problem
	Recovered uint64
	Reason    string
	Lag       time.Duration
}

func (p *Postgres) SeedTriggers(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `WITH progress AS (
 SELECT cursor_id,last_id FROM trigger_backfill WHERE cursor_id<last_id FOR UPDATE SKIP LOCKED
 ), batch AS MATERIALIZED (
 SELECT triggerid,status,templateid FROM triggers,progress WHERE triggerid>cursor_id AND triggerid<=last_id ORDER BY triggerid LIMIT 128
 ), seeded AS (
 INSERT INTO trigger_schedule(triggerid,due_clock)
 SELECT triggerid,0 FROM batch WHERE status=0 AND templateid IS NULL ON CONFLICT DO NOTHING
 ) UPDATE trigger_backfill b SET cursor_id=coalesce((SELECT max(triggerid) FROM batch),b.last_id) FROM progress`)
	return err
}

// ID zero claims the earliest deadline. The trigger row is the ownership
// token: no decision or acknowledgement can outlive its transaction.
func (p *Postgres) CheckTrigger(ctx context.Context, id uint64, clock func() time.Time) (TriggerCheck, error) {
	var c TriggerCheck
	var failure error
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout='1s'; SET LOCAL statement_timeout='4s'"); err != nil {
			return err
		}
		if id == 0 {
			now := clock()
			err := tx.QueryRow(ctx, `SELECT t.triggerid FROM trigger_schedule s JOIN triggers t USING(triggerid)
 WHERE (due_clock,due_ns)<=($1,$2) ORDER BY due_clock,due_ns,s.triggerid LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, now.Unix(), now.Nanosecond()).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			// A writer may have moved the deadline since the claim statement started.
			var sec int64
			var ns int
			err = tx.QueryRow(ctx, "SELECT due_clock,due_ns FROM trigger_schedule WHERE triggerid=$1 AND (due_clock,due_ns)<=($2,$3)", id, now.Unix(), now.Nanosecond()).Scan(&sec, &ns)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if sec != 0 {
				c.Lag = now.Sub(time.Unix(sec, int64(ns)))
			}
		}
		var source string
		var priority int
		var active bool
		err := tx.QueryRow(ctx, "SELECT expression,description,priority,status=0 AND templateid IS NULL FROM triggers WHERE triggerid=$1 FOR UPDATE", id).Scan(&source, &c.Name, &priority, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		c.ID = id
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
		// Cancellation during COMMIT may lose the response. Sequence IDs are
		// unique per attempted transition. Only publish a confirmed event.
		eventID := c.Opened.EventID
		if eventID == 0 {
			eventID = c.Recovered
		}
		if eventID != 0 {
			read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var committed bool
			check := p.pool.QueryRow(read, "SELECT EXISTS(SELECT FROM events WHERE eventid=$1 AND objectid=$2)", eventID, c.ID).Scan(&committed)
			if check == nil && committed {
				return c, nil
			}
			err = errors.Join(err, check)
		}
		return TriggerCheck{}, err
	}
	return c, failure
}

func (c *TriggerCheck) schedule(ctx context.Context, tx pgx.Tx, next time.Time) error {
	var sec *int64
	if !next.IsZero() {
		s := next.Unix()
		sec = &s
	}
	_, err := tx.Exec(ctx, `INSERT INTO trigger_schedule AS s(triggerid,due_clock,due_ns,reason) VALUES($1,$2,$3,$4)
 ON CONFLICT(triggerid) DO UPDATE SET due_clock=$2,due_ns=$3,reason=$4,failures=0
 WHERE (s.due_clock,s.due_ns,s.reason) IS DISTINCT FROM ($2,$3,$4)`, c.ID, sec, next.Nanosecond(), c.Reason)
	return err
}

func (c *TriggerCheck) evaluate(ctx context.Context, tx pgx.Tx, node expression.Node, refs []expression.FuncNode, priority int, clock func() time.Time) error {
	var locked bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1::bigint)", c.ID).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return ErrConflict
	}
	ids, enabled, err := bindTrigger(ctx, tx, c.ID, refs)
	if err != nil {
		return err
	}
	at := clock()
	if !enabled {
		c.Reason = "disabled_item"
		return c.schedule(ctx, tx, at.Add(time.Minute))
	}
	r := readings{values: make(map[expressionKey]observation)}
	for i, ref := range refs {
		if err := r.read(ctx, tx, ids[i], ref, at); err != nil {
			return err
		}
	}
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
