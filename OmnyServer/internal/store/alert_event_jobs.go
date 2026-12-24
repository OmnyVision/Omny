package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"omny.dev/server/internal/model"
)

type AlertQueries struct {
	pool interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
		QueryRow(context.Context, string, ...any) pgx.Row
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	}
}

type AlertJob struct {
	RecoveryOf uint64
	EventID    uint64
	Attempt    int64
	Created    time.Time
}

type AlertPlan struct {
	Ack      bool
	Severity *int
	Outcome  string
	Alerts   []model.Alert
}

type Planner func(context.Context, AlertQueries, model.Problem) (AlertPlan, error)

func (p *Postgres) ClaimAlertJob(ctx context.Context) (AlertJob, error) {
	var j AlertJob
	err := p.pool.QueryRow(ctx, `WITH ready AS (
 SELECT eventid FROM alert_event_jobs WHERE finished_at IS NULL
 AND available_at<=now() AND (lease_until IS NULL OR lease_until<=now())
 ORDER BY available_at,eventid LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE alert_event_jobs j SET attempt=attempt+1,lease_until=now()+interval '1 minute'
 FROM ready WHERE j.eventid=ready.eventid RETURNING j.eventid,attempt,created_at,coalesce(j.recovery_of,0)`).Scan(&j.EventID, &j.Attempt, &j.Created, &j.RecoveryOf)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return j, err
}

func (p *Postgres) RetryAlertJob(ctx context.Context, j AlertJob, reason string, delay time.Duration) error {
	return p.withAlertJob(ctx, j, func(tx pgx.Tx, _ bool) error {
		return oneRow(tx.Exec(ctx, `UPDATE alert_event_jobs SET last_error=$2,lease_until=NULL,
 available_at=clock_timestamp()+$3 * interval '1 millisecond' WHERE eventid=$1`, j.EventID, reason, delay.Milliseconds()))
	})
}

func finishJob(ctx context.Context, tx pgx.Tx, id uint64, outcome string) error {
	if outcome == "closed" {
		if _, err := tx.Exec(ctx, `DELETE FROM alert_event_operations WHERE eventid=$1`, id); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE alert_event_jobs SET finished_at=now(),outcome=$2,lease_until=NULL,last_error='' WHERE eventid=$1`, id, outcome)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}

// Serialize a single attempt. The original lease must still be live after
// lock waits and after writes, even when the update clears lease_until.
func (p *Postgres) withAlertJob(ctx context.Context, j AlertJob, fn func(pgx.Tx, bool) error) error {
	return pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var planned bool
		var deadline time.Time
		err := tx.QueryRow(ctx, `SELECT planned,lease_until FROM alert_event_jobs
 WHERE eventid=$1 AND attempt=$2 AND coalesce(recovery_of,0)=$3 AND finished_at IS NULL AND lease_until IS NOT NULL FOR UPDATE`, j.EventID, j.Attempt, j.RecoveryOf).Scan(&planned, &deadline)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err = checkJobLease(ctx, tx, deadline); err != nil {
			return err
		}
		if err = fn(tx, planned); err != nil {
			return err
		}
		return checkJobLease(ctx, tx, deadline)
	})
}

func checkJobLease(ctx context.Context, tx pgx.Tx, deadline time.Time) error {
	var live bool
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()<$1::timestamptz", deadline).Scan(&live); err != nil {
		return err
	}
	if !live {
		return ErrConflict
	}
	return nil
}

// Lock the exact problem after its job. A recovery keeps the opening ID
// even when retention has already removed the original event.
func (p *Postgres) withAlertEvent(ctx context.Context, j AlertJob, fn func(pgx.Tx, model.Problem, bool) error) error {
	return p.withAlertJob(ctx, j, func(tx pgx.Tx, planned bool) error {
		var pr model.Problem
		if j.RecoveryOf != 0 {
			err := tx.QueryRow(ctx, `SELECT p.eventid,p.objectid,r.clock,r.severity,r.name,p.r_eventid
 FROM problem p JOIN events r ON r.eventid=p.r_eventid AND r.objectid=p.objectid
 WHERE r.eventid=$1 AND p.eventid=$2 AND r.value=0 AND p.source=0 AND p.object=0
 AND r.source=0 AND r.object=0 FOR UPDATE OF p`, j.EventID, j.RecoveryOf).Scan(&pr.EventID, &pr.ObjectID, &pr.Clock, &pr.Severity, &pr.Name, &pr.REventID)
			if err != nil {
				return err
			}
			return fn(tx, pr, planned)
		}
		var closed bool
		err := tx.QueryRow(ctx, `SELECT e.eventid,e.objectid,e.clock,e.severity,e.name,p.r_eventid IS NOT NULL
 FROM problem p JOIN events e USING(eventid) WHERE e.eventid=$1 AND e.value=1 AND e.objectid=p.objectid FOR UPDATE OF p`, j.EventID).Scan(&pr.EventID, &pr.ObjectID, &pr.Clock, &pr.Severity, &pr.Name, &closed)
		if err != nil {
			return err
		}
		if closed {
			return finishJob(ctx, tx, j.EventID, "closed")
		}
		return fn(tx, pr, planned)
	})
}

// ProblemHost runs under the planner's problem row lock. A NULL hostid
// records a known absence, distinct from an incident not yet planned.
func (q AlertQueries) ProblemHost(ctx context.Context, openingID, triggerID uint64) (uint64, string, error) {
	var id uint64
	var name string
	err := q.pool.QueryRow(ctx, "SELECT coalesce(hostid,0),host_name FROM problem_hosts WHERE eventid=$1", openingID).Scan(&id, &name)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, name, err
	}
	id, name, err = q.triggerHost(ctx, triggerID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return 0, "", err
	}
	err = oneRow(q.pool.Exec(ctx, "INSERT INTO problem_hosts(eventid,hostid,host_name) VALUES($1,nullif($2::bigint,0),$3)", openingID, id, name))
	return id, name, err
}

// A concurrent INSERT/UPDATE of the same root makes a repeatable-read writer
// abort with 40001. The retry sees the winner and never replaces an active root.
func (p *Postgres) PlanAlertJob(ctx context.Context, j AlertJob, plan Planner) ([]string, error) {
	var keys []string
	err := p.withAlertEvent(ctx, j, func(tx pgx.Tx, pr model.Problem, planned bool) error {
		if !planned {
			result, err := plan(ctx, AlertQueries{tx}, pr)
			if err != nil {
				return err
			}
			if j.RecoveryOf != 0 && (result.Ack || result.Severity != nil) {
				if err := oneRow(tx.Exec(ctx, `UPDATE problem SET acknowledged=CASE WHEN $4 THEN 1 ELSE acknowledged END,
 severity=coalesce($5,severity) WHERE eventid=$1 AND r_eventid=$2 AND objectid=$3`, j.RecoveryOf, j.EventID, pr.ObjectID, result.Ack, result.Severity)); err != nil {
					return err
				}
			}
			if len(result.Alerts) == 0 {
				return finishJob(ctx, tx, j.EventID, result.Outcome)
			}
			for i, a := range result.Alerts {
				if err := oneRow(tx.Exec(ctx, `INSERT INTO alert_event_operations
 (eventid,dedupe_key,position,actionid,mediatypeid,userid,escalation_id,subject,message,idempotency_key,recipient_required)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, j.EventID, a.DedupeKey, i, a.ActionID,
					a.MediaTypeID, a.UserID, a.EscalationID, a.Subject, a.Message, a.IdempotencyKey, a.RecipientRequired)); err != nil {
					return err
				}
				keys = append(keys, a.DedupeKey)
			}
			return oneRow(tx.Exec(ctx, "UPDATE alert_event_jobs SET planned=true WHERE eventid=$1", j.EventID))
		}
		rows, err := tx.Query(ctx, "SELECT dedupe_key FROM alert_event_operations WHERE eventid=$1 ORDER BY position", j.EventID)
		if err != nil {
			return err
		}
		keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err == nil && len(keys) == 0 {
			return ErrNotFound
		}
		return err
	})
	return keys, err
}

func (p *Postgres) EnqueueAlert(ctx context.Context, j AlertJob, key string) (bool, error) {
	done := true
	err := p.withAlertEvent(ctx, j, func(tx pgx.Tx, _ model.Problem, planned bool) error {
		if !planned {
			return ErrConflict
		}
		a := model.Alert{EventID: j.EventID, DedupeKey: key}
		if err := tx.QueryRow(ctx, `DELETE FROM alert_event_operations
 WHERE eventid=$1 AND dedupe_key=$2
 RETURNING actionid,mediatypeid,userid,escalation_id,subject,message,idempotency_key,recipient_required,floor(extract(epoch from statement_timestamp()))::bigint,
 NOT EXISTS(SELECT FROM alert_event_operations WHERE eventid=$1 AND dedupe_key<>$2)`, j.EventID, key).
			Scan(&a.ActionID, &a.MediaTypeID, &a.UserID, &a.EscalationID, &a.Subject, &a.Message, &a.IdempotencyKey, &a.RecipientRequired, &a.NextAttemptAt, &done); err != nil {
			return err
		}
		// A saved plan can outlive its user. Keep the route targeted even
		// when there is no longer a valid FK to put on the alert.
		if j.RecoveryOf != 0 && a.UserID != nil {
			var id uint64
			err := tx.QueryRow(ctx, "SELECT userid FROM users WHERE userid=$1 FOR KEY SHARE", *a.UserID).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				a.UserID = nil
				a.RecipientRequired = true
			} else if err != nil {
				return err
			}
		}
		_, err := (AlertQueries{tx}).CreateAlert(ctx, a)
		if errors.Is(err, ErrConflict) {
			var same bool
			err = tx.QueryRow(ctx, `SELECT eventid=$2 AND actionid=$3 AND mediatypeid IS NOT DISTINCT FROM $4
 AND userid IS NOT DISTINCT FROM $5 AND escalation_id IS NOT DISTINCT FROM $6 AND subject=$7 AND message=$8
 AND (userid IS NOT NULL OR recipient_required=$9)
 FROM alerts WHERE dedupe_key=$1 FOR SHARE`, key, j.EventID, a.ActionID, a.MediaTypeID, a.UserID, a.EscalationID, a.Subject, a.Message, a.RecipientRequired).Scan(&same)
			if err == nil && !same {
				return ErrConflict
			}
		}
		if err != nil {
			return err
		}
		if done {
			return finishJob(ctx, tx, j.EventID, "queued")
		}
		return nil
	})
	return done && err == nil, err
}
