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
	EventID uint64
	Attempt int64
	Created time.Time
}

type AlertPlan struct {
	Outcome string
	Alerts  []model.Alert
}

type Planner func(context.Context, AlertQueries, model.Problem) (AlertPlan, error)

func (p *Postgres) ClaimAlertJob(ctx context.Context) (AlertJob, error) {
	var j AlertJob
	err := p.pool.QueryRow(ctx, `WITH ready AS (
 SELECT eventid FROM alert_event_jobs WHERE finished_at IS NULL
 AND available_at<=now() AND (lease_until IS NULL OR lease_until<=now())
 ORDER BY available_at,eventid LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE alert_event_jobs j SET attempt=attempt+1,lease_until=now()+interval '1 minute'
 FROM ready WHERE j.eventid=ready.eventid RETURNING j.eventid,attempt,created_at`).Scan(&j.EventID, &j.Attempt, &j.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return j, err
}

func (p *Postgres) RetryAlertJob(ctx context.Context, j AlertJob, reason string, delay time.Duration) error {
	tag, err := p.pool.Exec(ctx, `UPDATE alert_event_jobs SET last_error=$3,lease_until=NULL,
 available_at=now()+$4 * interval '1 millisecond'
 WHERE eventid=$1 AND attempt=$2 AND finished_at IS NULL AND lease_until>clock_timestamp()`, j.EventID, j.Attempt, reason, delay.Milliseconds())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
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

// Lock the generation before the exact opening. Recovery updates the same problem row.
func (p *Postgres) withOpening(ctx context.Context, j AlertJob, fn func(pgx.Tx, model.Problem, bool) error) error {
	return pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var owned, planned bool
		if err := tx.QueryRow(ctx, `SELECT attempt=$2 AND lease_until IS NOT NULL AND lease_until>clock_timestamp() AND finished_at IS NULL, planned
 FROM alert_event_jobs WHERE eventid=$1 FOR UPDATE`, j.EventID, j.Attempt).Scan(&owned, &planned); err != nil {
			return err
		}
		if !owned {
			return ErrConflict
		}
		var pr model.Problem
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

// A concurrent INSERT/UPDATE of the same root makes a repeatable-read writer
// abort with 40001. The retry sees the winner and never replaces an active root.
func (p *Postgres) PlanAlertJob(ctx context.Context, j AlertJob, plan Planner) ([]string, error) {
	var keys []string
	err := p.withOpening(ctx, j, func(tx pgx.Tx, pr model.Problem, planned bool) error {
		if !planned {
			result, err := plan(ctx, AlertQueries{tx}, pr)
			if err != nil {
				return err
			}
			if len(result.Alerts) == 0 {
				return finishJob(ctx, tx, j.EventID, result.Outcome)
			}
			for i, a := range result.Alerts {
				if _, err := tx.Exec(ctx, `INSERT INTO alert_event_operations
 (eventid,dedupe_key,position,actionid,mediatypeid,userid,escalation_id,subject,message,idempotency_key)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, j.EventID, a.DedupeKey, i, a.ActionID,
					a.MediaTypeID, a.UserID, a.EscalationID, a.Subject, a.Message, a.IdempotencyKey); err != nil {
					return err
				}
				keys = append(keys, a.DedupeKey)
			}
			_, err = tx.Exec(ctx, "UPDATE alert_event_jobs SET planned=true WHERE eventid=$1", j.EventID)
			return err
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
	err := p.withOpening(ctx, j, func(tx pgx.Tx, _ model.Problem, planned bool) error {
		if !planned {
			return ErrConflict
		}
		a := model.Alert{EventID: j.EventID, DedupeKey: key}
		if err := tx.QueryRow(ctx, `DELETE FROM alert_event_operations
 WHERE eventid=$1 AND dedupe_key=$2
 RETURNING actionid,mediatypeid,userid,escalation_id,subject,message,idempotency_key,
 NOT EXISTS(SELECT FROM alert_event_operations WHERE eventid=$1 AND dedupe_key<>$2)`, j.EventID, key).
			Scan(&a.ActionID, &a.MediaTypeID, &a.UserID, &a.EscalationID, &a.Subject, &a.Message, &a.IdempotencyKey, &done); err != nil {
			return err
		}
		a.NextAttemptAt = time.Now().Unix()
		_, err := (AlertQueries{tx}).CreateAlert(ctx, a)
		if errors.Is(err, ErrConflict) {
			var same bool
			err = tx.QueryRow(ctx, `SELECT eventid=$2 AND actionid=$3 AND mediatypeid IS NOT DISTINCT FROM $4
 AND userid IS NOT DISTINCT FROM $5 AND escalation_id IS NOT DISTINCT FROM $6 AND subject=$7 AND message=$8
 FROM alerts WHERE dedupe_key=$1 FOR SHARE`, key, j.EventID, a.ActionID, a.MediaTypeID, a.UserID, a.EscalationID, a.Subject, a.Message).Scan(&same)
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

// CheckOpeningAlert authorizes the start of one send. No lock spans network I/O.
func (p *Postgres) CheckOpeningAlert(ctx context.Context, id, event uint64) (bool, error) {
	var active bool
	err := p.pool.QueryRow(ctx, `WITH state AS (
 SELECT EXISTS (
   SELECT FROM problem p JOIN events e USING(eventid)
   WHERE p.eventid=$2 AND p.r_eventid IS NULL AND e.value=1
 ) AS open
 ), cancelled AS (
 UPDATE alerts SET status=3,last_error='opening no longer active'
 WHERE alertid=$1 AND eventid=$2 AND status=0 AND dedupe_key NOT LIKE 'recovery:%'
 AND NOT (SELECT open FROM state))
 SELECT open AND EXISTS(SELECT FROM alerts WHERE alertid=$1 AND eventid=$2 AND status=0) FROM state`, id, event).Scan(&active)
	return active, err
}
