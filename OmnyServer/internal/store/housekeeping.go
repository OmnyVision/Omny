package store

import "context"

func (p *Postgres) CleanupEvents(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM events e WHERE clock < $1
 AND NOT EXISTS (SELECT FROM alert_event_jobs j WHERE (j.eventid=e.eventid OR j.recovery_of=e.eventid) AND j.finished_at IS NULL)
 AND NOT EXISTS (SELECT FROM alerts a WHERE a.eventid=e.eventid AND a.status=0)`, before)
	return err
}

func (p *Postgres) CleanupAuditLog(ctx context.Context, before int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM auditlog WHERE clock < $1`, before)
	return err
}

func (p *Postgres) CleanupClosedProblems(ctx context.Context, before int64) error {
	if _, err := p.pool.Exec(ctx, `DELETE FROM alert_event_jobs WHERE finished_at < now()-interval '30 days'`); err != nil {
		return err
	}
	_, err := p.pool.Exec(ctx, `DELETE FROM problem p WHERE r_eventid IS NOT NULL AND r_clock < $1
 AND NOT EXISTS (SELECT FROM alert_event_jobs j WHERE j.eventid IN (p.eventid,p.r_eventid) AND j.finished_at IS NULL)
 AND NOT EXISTS (SELECT FROM alerts a WHERE a.eventid IN (p.eventid,p.r_eventid) AND a.status=0)`, before)
	return err
}
