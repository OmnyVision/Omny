package store

import "context"

func (p *Postgres) CleanupEvents(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM events WHERE clock < $1`, before)
	return err
}

func (p *Postgres) CleanupAuditLog(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM auditlog WHERE clock < $1`, before)
	return err
}

func (p *Postgres) CleanupClosedProblems(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM problem WHERE r_eventid IS NOT NULL AND r_clock < $1`, before)
	return err
}
