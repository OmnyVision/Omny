package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"omny.dev/server/internal/model"
)

var (
	ErrLeaseLost     = errors.New("delivery lease lost")
	ErrOpeningClosed = errors.New("opening closed")
	ErrCommitUnknown = errors.New("delivery commit unknown")
)

type Delivery struct {
	model.Alert       `json:"-"`
	Generation        int64 `json:"-"`
	RecipientRequired bool  `json:"-"`
}

type DeliveryResult struct {
	Status, Retries, Step int
	Delay                 time.Duration
	Failure               string
	// Zero means no external attempt (preparation failure or deferral).
	Outcome int
}

func (p *Postgres) ClaimDelivery(ctx context.Context, ttl time.Duration) (Delivery, error) {
	var d Delivery
	if ttl.Milliseconds() <= 0 {
		return d, ErrConflict
	}
	row := p.pool.QueryRow(ctx, `
 UPDATE alerts SET delivery_generation=delivery_generation+1,
   delivery_lease_until=clock_timestamp()+$1*interval '1 millisecond',
   idempotency_key=CASE WHEN idempotency_key='' THEN gen_random_uuid()::text ELSE idempotency_key END
 WHERE alertid=(
   SELECT alertid FROM alerts WHERE status=0
   AND next_attempt_at<=floor(extract(epoch from statement_timestamp()))::bigint
   AND (delivery_lease_until IS NULL OR delivery_lease_until<=statement_timestamp())
   ORDER BY next_attempt_at,alertid LIMIT 1 FOR UPDATE SKIP LOCKED
 ) RETURNING `+alertColumns+`,delivery_generation,recipient_required`, ttl.Milliseconds())
	var err error
	d.Alert, err = scanAlert(row, &d.Generation, &d.RecipientRequired)
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrNotFound
	}
	return d, err
}

func oneRow(tag pgconn.CommandTag, err error) error {
	if err == nil && tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
}

// Both locks are taken in recovery order. Materializing the locked row ensures
// that the clock is sampled after a possible wait, even without a row update.
const openingSQL = `SELECT p.r_eventid IS NULL AND e.value=1 AND p.objectid=e.objectid
 FROM problem p JOIN events e USING(eventid) WHERE p.eventid=$1 FOR UPDATE OF p`

func (q AlertQueries) lockDelivery(ctx context.Context, d Delivery) (time.Time, error) {
	var until time.Time
	var live, open bool
	var status int
	err := q.pool.QueryRow(ctx, `
 WITH source AS MATERIALIZED (
   SELECT CASE WHEN $4::text LIKE 'recovery:%' THEN true
               ELSE coalesce((`+openingSQL+`),false) END AS active
 ), locked AS MATERIALIZED (
   SELECT a.status,coalesce(a.delivery_lease_until,'epoch') AS deadline,source.active
   FROM source CROSS JOIN alerts a
   WHERE a.eventid=$1 AND a.alertid=$2 AND a.delivery_generation=$3 AND a.dedupe_key=$4
   FOR UPDATE OF a
 )
 SELECT status,deadline,active,deadline>clock_timestamp() FROM locked`, d.EventID, d.AlertID, d.Generation, d.DedupeKey).Scan(&status, &until, &open, &live)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return until, ErrLeaseLost
	case err != nil:
		return until, err
	case status == 3:
		return time.Time{}, ErrOpeningClosed
	case status != 0 || !live:
		return until, ErrLeaseLost
	case !open:
		return until, ErrOpeningClosed
	default:
		return until, nil
	}
}

func (p *Postgres) CheckDelivery(ctx context.Context, d Delivery) error {
	until, err := (AlertQueries{p.pool}).lockDelivery(ctx, d)
	if errors.Is(err, ErrOpeningClosed) && !until.IsZero() {
		// An orphaned pending alert needs cancellation under a fresh ownership check.
		return p.withDelivery(ctx, d, nil)
	}
	return err
}

func (p *Postgres) withDelivery(ctx context.Context, d Delivery, fn func(pgx.Tx) error) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	until, err := (AlertQueries{tx}).lockDelivery(ctx, d)
	closed := errors.Is(err, ErrOpeningClosed) && !until.IsZero()
	if closed {
		err = oneRow(tx.Exec(ctx, `UPDATE alerts SET status=3,active_step_id=NULL,delivery_lease_until=NULL,last_error='opening no longer active' WHERE alertid=$1`, d.AlertID))
	} else if err == nil && fn != nil {
		err = fn(tx)
	}
	if err != nil {
		return err
	}
	// A trigger or another lock may have delayed the mutation. Check the original
	// deadline also for renewal, when the row already contains the new deadline.
	var live bool
	if err = tx.QueryRow(ctx, "SELECT clock_timestamp()<$1::timestamptz", until).Scan(&live); err != nil {
		return err
	}
	if !live {
		return ErrLeaseLost
	}
	if err = tx.Commit(ctx); err != nil {
		return errors.Join(ErrCommitUnknown, err)
	}
	if closed {
		return ErrOpeningClosed
	}
	return nil
}

func (p *Postgres) RenewDelivery(ctx context.Context, d Delivery, ttl time.Duration) error {
	if ttl.Milliseconds() <= 0 {
		return ErrConflict
	}
	return p.withDelivery(ctx, d, func(tx pgx.Tx) error {
		return oneRow(tx.Exec(ctx, `UPDATE alerts SET delivery_lease_until=clock_timestamp()+$2*interval '1 millisecond' WHERE alertid=$1`, d.AlertID, ttl.Milliseconds()))
	})
}

func (p *Postgres) FinishDelivery(ctx context.Context, d Delivery, r DeliveryResult) error {
	return p.withDelivery(ctx, d, func(tx pgx.Tx) error {
		if r.Outcome != 0 {
			err := oneRow(tx.Exec(ctx, `INSERT INTO alert_deliveries(alertid,delivery_generation,attempt,status,error,sent_at,escalation_step)
 VALUES($1,$2,$3,$4,$5,floor(extract(epoch from now()))::bigint,$6)`, d.AlertID, d.Generation, d.Retries+1, r.Outcome, r.Failure, r.Step))
			if err != nil {
				return err
			}
		}
		return oneRow(tx.Exec(ctx, `UPDATE alerts SET status=$2,retries=$3,last_error=$4,delivery_lease_until=NULL,
 active_step_id=CASE WHEN $6::integer=1 THEN NULL ELSE active_step_id END,
 sent_at=CASE WHEN $2=1 THEN floor(extract(epoch from now()))::bigint ELSE sent_at END,
 next_attempt_at=CASE WHEN $2=0 THEN ceil(extract(epoch from clock_timestamp())+$5::bigint)::bigint ELSE next_attempt_at END
 WHERE alertid=$1`, d.AlertID, r.Status, r.Retries, r.Failure, int64(r.Delay/time.Second), r.Outcome))
	})
}

// A receipt survives later claims, including scheduled repetitions of the same step.
func (p *Postgres) DeliveryRecorded(ctx context.Context, d Delivery) (bool, error) {
	var recorded, owned bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM alert_deliveries WHERE alertid=$1 AND delivery_generation=$2),
 coalesce(delivery_generation=$2 AND status=0 AND delivery_lease_until>clock_timestamp(),false) FROM alerts WHERE alertid=$1`, d.AlertID, d.Generation).Scan(&recorded, &owned)
	if err == nil && !recorded && !owned {
		return false, ErrLeaseLost
	}
	return recorded, err
}

func (p *Postgres) RetryAlert(ctx context.Context, id uint64) (model.Alert, error) {
	var result model.Alert
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var gen int64
		var free bool
		a, err := scanAlert(tx.QueryRow(ctx, "SELECT "+alertColumns+",delivery_generation,delivery_lease_until IS NULL FROM alerts WHERE alertid=$1", id), &gen, &free)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !free {
			return ErrConflict
		}
		if !strings.HasPrefix(a.DedupeKey, "recovery:") {
			var open bool
			err = tx.QueryRow(ctx, openingSQL, a.EventID).Scan(&open)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !open {
				return ErrConflict
			}
			if err != nil {
				return err
			}
		}
		result, err = scanAlert(tx.QueryRow(ctx, `UPDATE alerts SET status=0,next_attempt_at=floor(extract(epoch from clock_timestamp()))::bigint
 WHERE alertid=$1 AND eventid=$2 AND delivery_lease_until IS NULL AND status=$3 AND delivery_generation=$4 AND next_attempt_at=$5 AND
 (status=2 OR (status=0 AND next_attempt_at>extract(epoch from clock_timestamp()) AND escalation_id IS NULL))
 RETURNING `+alertColumns, id, a.EventID, a.Status, gen, a.NextAttemptAt))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if strings.HasPrefix(a.DedupeKey, "recovery:v2:") {
			// The UPDATE owns the alert lock. Check the link on a fresh snapshot
			// in case cleanup won that lock and removed the closed problem.
			var retained bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM problem WHERE r_eventid=$1)", a.EventID).Scan(&retained); err != nil {
				return err
			}
			if !retained {
				return ErrConflict
			}
		}
		return nil
	})
	return result, err
}
