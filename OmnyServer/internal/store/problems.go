package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// Создаёт событие проблемы и запись открытой проблемы.
func (p *Postgres) CreateProblem(ctx context.Context, pr model.Problem) (model.Problem, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return pr, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(pr.ObjectID)); err != nil {
		return pr, err
	}
	var open bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM problem WHERE objectid=$1 AND r_eventid IS NULL)`, pr.ObjectID).Scan(&open); err != nil {
		return pr, err
	}
	if open {
		return model.Problem{}, nil
	}
	var eventID uint64
	err = tx.QueryRow(ctx, `
		INSERT INTO events (source, object, objectid, clock, value, name, severity)
		VALUES (0, 0, $1, $2, 1, $3, $4)
		RETURNING eventid`,
		pr.ObjectID, pr.Clock, pr.Name, pr.Severity).Scan(&eventID)
	if err != nil {
		return pr, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO problem (eventid, source, object, objectid, clock, severity, name)
		VALUES ($1, 0, 0, $2, $3, $4, $5)`,
		eventID, pr.ObjectID, pr.Clock, pr.Severity, pr.Name)
	if err != nil {
		return pr, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO alert_event_jobs(eventid) VALUES ($1)", eventID); err != nil {
		return pr, err
	}
	pr.EventID = eventID
	return pr, tx.Commit(ctx)
}

// Закрывает открытую проблему триггера (восстановление).
func (p *Postgres) CloseProblem(ctx context.Context, triggerID uint64, clock int64) error {
	_, err := p.RecoverProblem(ctx, triggerID, clock)
	return err
}

// Фиксация единственного перехода в восстановленное состояние.
func (p *Postgres) RecoverProblem(ctx context.Context, triggerID uint64, clock int64) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(triggerID)); err != nil {
		return false, err
	}
	var eventID uint64
	var name string
	var severity int
	err = tx.QueryRow(ctx, `
		SELECT eventid, name, severity FROM problem
		WHERE objectid = $1 AND r_eventid IS NULL
		ORDER BY eventid DESC LIMIT 1`, triggerID).Scan(&eventID, &name, &severity)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	var rEventID uint64
	err = tx.QueryRow(ctx, `
		INSERT INTO events (source, object, objectid, clock, value, name, severity)
		VALUES (0, 0, $1, $2, 0, $3, $4)
		RETURNING eventid`,
		triggerID, clock, name, severity).Scan(&rEventID)
	if err != nil {
		return false, err
	}

	_, err = tx.Exec(ctx, `UPDATE problem SET r_eventid = $1, r_clock = $2 WHERE eventid = $3`, rEventID, clock, eventID)
	if err != nil {
		return false, err
	}
	// Revoke pending deliveries in the same transaction, before a new opening
	// can acquire the trigger lock. Recovery messages have their own lifecycle.
	if _, err = tx.Exec(ctx, `UPDATE alerts SET status=3, active_step_id=NULL, delivery_lease_until=NULL,last_error='opening no longer active'
 WHERE eventid=$1 AND status=0 AND dedupe_key NOT LIKE 'recovery:%'`, eventID); err != nil {
		return false, err
	}
	err = tx.Commit(ctx)
	return err == nil, err
}

// Сообщает, есть ли у триггера открытая проблема.
func (p *Postgres) HasOpenProblem(ctx context.Context, triggerID uint64) (bool, error) {
	var exists bool
	err := p.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM problem WHERE objectid = $1 AND r_eventid IS NULL)`, triggerID,
	).Scan(&exists)
	return exists, err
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

// GetOpenProblemByObject возвращает открытую проблему триггера (objectid).
func (p *Postgres) GetOpenProblemByObject(ctx context.Context, objectID uint64) (model.Problem, error) {
	var pr model.Problem
	err := p.pool.QueryRow(ctx, `
		SELECT eventid, objectid, clock, severity, name, acknowledged, r_eventid
		FROM problem WHERE objectid = $1 AND r_eventid IS NULL
		ORDER BY eventid DESC LIMIT 1`, objectID).
		Scan(&pr.EventID, &pr.ObjectID, &pr.Clock, &pr.Severity, &pr.Name, &pr.Acknowledged, &pr.REventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Problem{}, ErrNotFound
	}
	return pr, err
}

// UpdateProblemSeverityByEvent меняет severity проблемы по eventid.
func (p *Postgres) UpdateProblemSeverityByEvent(ctx context.Context, eventID uint64, severity int) error {
	_, err := p.pool.Exec(ctx, `UPDATE problem SET severity = $1 WHERE eventid = $2`, severity, eventID)
	return err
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
