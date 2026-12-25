package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// Создаёт событие проблемы и запись открытой проблемы.
func (p *Postgres) CreateProblem(ctx context.Context, pr model.Problem, expectedVersion int64) (model.Problem, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return pr, err
	}
	defer tx.Rollback(ctx)
	created, err := openProblem(ctx, tx, pr, expectedVersion, 0)
	if err != nil || created.EventID == 0 {
		return created, err
	}
	return created, tx.Commit(ctx)
}

func openProblem(ctx context.Context, tx pgx.Tx, pr model.Problem, expectedVersion int64, ns int) (model.Problem, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(pr.ObjectID)); err != nil {
		return pr, err
	}
	// The same trigger may have opened and recovered while history was read.
	// Advance the generation only in the transaction that creates the opening.
	tag, err := tx.Exec(ctx, `UPDATE triggers SET opening_version=opening_version+1
 WHERE triggerid=$1 AND opening_version=$2 AND NOT discovery_suspended
 AND NOT EXISTS (SELECT FROM problem WHERE objectid=$1 AND r_eventid IS NULL AND source=0 AND object=0)`,
		pr.ObjectID, expectedVersion)
	if err != nil {
		return pr, err
	}
	if tag.RowsAffected() == 0 {
		return model.Problem{}, nil
	}
	var eventID uint64
	err = tx.QueryRow(ctx, `
		INSERT INTO events (source, object, objectid, clock, value, name, severity,ns)
		VALUES (0, 0, $1, $2, 1, $3, $4,$5)
		RETURNING eventid`,
		pr.ObjectID, pr.Clock, pr.Name, pr.Severity, ns).Scan(&eventID)
	if err != nil {
		return pr, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO problem (eventid, source, object, objectid, clock, severity, name,ns)
		VALUES ($1, 0, 0, $2, $3, $4, $5,$6)`,
		eventID, pr.ObjectID, pr.Clock, pr.Severity, pr.Name, ns)
	if err != nil {
		return pr, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO alert_event_jobs(eventid) VALUES ($1)", eventID); err != nil {
		return pr, err
	}
	pr.EventID = eventID
	return pr, nil
}

// Фиксация единственного перехода в восстановленное состояние.
func (p *Postgres) RecoverProblem(ctx context.Context, triggerID, eventID uint64, clock int64) (uint64, error) {
	if triggerID == 0 || eventID == 0 {
		return 0, ErrConflict
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rEventID, err := closeProblem(ctx, tx, triggerID, eventID, clock, 0)
	if err != nil || rEventID == 0 {
		return rEventID, err
	}
	if err = tx.Commit(ctx); err != nil {
		// A lost response is not evidence that the transaction rolled back.
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		var committed bool
		check := p.pool.QueryRow(read, `SELECT EXISTS(SELECT FROM problem p JOIN events r ON r.eventid=p.r_eventid
 WHERE p.eventid=$1 AND p.r_eventid=$2 AND p.objectid=$3 AND r.objectid=p.objectid AND r.value=0)`, eventID, rEventID, triggerID).Scan(&committed)
		if check != nil || !committed {
			return 0, errors.Join(err, check)
		}
	}
	return rEventID, nil
}

// Возвращает открытые проблемы.
func (p *Postgres) ListProblems(ctx context.Context) ([]model.Problem, error) {
	start := time.Now()
	defer p.observeQuery(start)
	rows, err := p.pool.Query(ctx, `
		SELECT eventid, objectid, clock, severity, name, acknowledged, r_eventid
		FROM problem WHERE r_eventid IS NULL ORDER BY eventid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Problem
	for rows.Next() {
		var pr model.Problem
		if err := rows.Scan(&pr.EventID, &pr.ObjectID, &pr.Clock, &pr.Severity, &pr.Name, &pr.Acknowledged, &pr.REventID); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

func (p *Postgres) AckProblem(ctx context.Context, eventID uint64) error {
	_, err := p.pool.Exec(ctx, `UPDATE problem SET acknowledged = 1 WHERE eventid = $1`, eventID)
	return err
}

type TriggerState struct {
	OpeningID uint64
	Version   int64
}

// Read both values from one PostgreSQL snapshot, even when there is no opening.
func (p *Postgres) GetTriggerState(ctx context.Context, triggerID uint64) (TriggerState, error) {
	return triggerState(ctx, p.pool, triggerID)
}

func triggerState(ctx context.Context, q stateQueries, triggerID uint64) (TriggerState, error) {
	var state TriggerState
	err := q.QueryRow(ctx, `
		SELECT opening_version, COALESCE((
			SELECT eventid FROM problem WHERE objectid=$1 AND r_eventid IS NULL
			AND source=0 AND object=0 ORDER BY eventid DESC LIMIT 1
		), 0) FROM triggers WHERE triggerid=$1 AND NOT discovery_suspended`, triggerID).Scan(&state.Version, &state.OpeningID)
	if errors.Is(err, pgx.ErrNoRows) {
		return TriggerState{}, ErrNotFound
	}
	return state, err
}

// Возвращает последние события.
func (p *Postgres) ListEvents(ctx context.Context) ([]model.Event, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT eventid, source, object, objectid, clock, value, name, severity
		FROM events ORDER BY eventid DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Event
	for rows.Next() {
		var e model.Event
		if err := rows.Scan(&e.EventID, &e.Source, &e.Object, &e.ObjectID, &e.Clock, &e.Value, &e.Name, &e.Severity); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func closeProblem(ctx context.Context, tx pgx.Tx, triggerID, eventID uint64, clock int64, ns int) (uint64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(triggerID)); err != nil {
		return 0, err
	}

	var name string
	var severity int
	err := tx.QueryRow(ctx, `
		SELECT p.name, p.severity FROM problem p JOIN triggers t ON t.triggerid=p.objectid
		WHERE p.objectid=$1 AND p.eventid=$2 AND p.source=0 AND p.object=0 AND p.r_eventid IS NULL
		AND NOT t.discovery_suspended FOR UPDATE OF p FOR SHARE OF t`, triggerID, eventID).Scan(&name, &severity)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	var rEventID uint64
	err = tx.QueryRow(ctx, `
		INSERT INTO events (source, object, objectid, clock, value, name, severity,ns)
		VALUES (0, 0, $1, $2, 0, $3, $4,$5)
		RETURNING eventid`,
		triggerID, clock, name, severity, ns).Scan(&rEventID)
	if err != nil {
		return 0, err
	}

	err = oneRow(tx.Exec(ctx, `UPDATE problem SET r_eventid=$1,r_clock=$2 WHERE eventid=$3 AND objectid=$4 AND r_eventid IS NULL`, rEventID, clock, eventID, triggerID))
	if err != nil {
		return 0, err
	}
	// Revoke pending deliveries in the same transaction, before a new opening
	// can acquire the trigger lock. Recovery messages have their own lifecycle.
	if _, err = tx.Exec(ctx, `UPDATE alerts SET status=3, active_step_id=NULL, delivery_lease_until=NULL,last_error='opening no longer active'
 WHERE eventid=$1 AND status=0 AND dedupe_key NOT LIKE 'recovery:%'`, eventID); err != nil {
		return 0, err
	}
	if err = oneRow(tx.Exec(ctx, "INSERT INTO alert_event_jobs(eventid,recovery_of) VALUES ($1,$2)", rEventID, eventID)); err != nil {
		return 0, err
	}
	return rEventID, nil
}
