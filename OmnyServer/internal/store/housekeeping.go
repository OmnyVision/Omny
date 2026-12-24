package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) CleanupEvents(ctx context.Context, before int64) error {
	return p.cleanupHistory(ctx, before,
		`SELECT eventid FROM events WHERE eventid > $1 AND clock < $2 ORDER BY eventid LIMIT 256 FOR UPDATE`,
		`SELECT alertid FROM alerts WHERE eventid=ANY($1) ORDER BY alertid FOR UPDATE`,
		`DELETE FROM events e WHERE e.eventid=ANY($1)
 AND NOT EXISTS (SELECT FROM alert_event_jobs j WHERE (j.eventid=e.eventid OR j.recovery_of=e.eventid) AND j.finished_at IS NULL)
 AND NOT EXISTS (SELECT FROM alerts a WHERE a.eventid=e.eventid AND a.status=0)`)
}

func (p *Postgres) CleanupAuditLog(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM auditlog WHERE clock < $1`, before)
	return err
}

func (p *Postgres) CleanupClosedProblems(ctx context.Context, before int64) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM alert_event_jobs WHERE finished_at < now()-interval '30 days'`); err != nil {
		return err
	}
	return p.cleanupHistory(ctx, before,
		`SELECT eventid FROM problem WHERE eventid > $1 AND r_eventid IS NOT NULL AND r_clock < $2 ORDER BY eventid LIMIT 256 FOR UPDATE`,
		`SELECT alertid FROM alerts WHERE eventid IN
 (SELECT unnest($1::bigint[]) UNION ALL SELECT r_eventid FROM problem WHERE eventid=ANY($1)) ORDER BY alertid FOR UPDATE`,
		`DELETE FROM problem p WHERE p.eventid=ANY($1)
 AND NOT EXISTS (SELECT FROM alert_event_jobs j WHERE j.eventid IN (p.eventid,p.r_eventid) AND j.finished_at IS NULL)
 AND NOT EXISTS (SELECT FROM alerts a WHERE a.eventid IN (p.eventid,p.r_eventid) AND a.status=0)`)
}

// RetryAlert updates the child row. Lock it after the parent and take a fresh
// READ COMMITTED snapshot for deletion, including retries accepted during a wait.
func (p *Postgres) cleanupHistory(ctx context.Context, before int64, candidates, lockAlerts, remove string) error {
	var cursor int64
	for {
		previous := cursor
		err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, candidates, cursor, before)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil || len(ids) == 0 {
				return err
			}
			cursor = ids[len(ids)-1]
			if _, err = tx.Exec(ctx, lockAlerts, ids); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, remove, ids)
			return err
		})
		if err != nil || previous == cursor {
			return err
		}
	}
}
