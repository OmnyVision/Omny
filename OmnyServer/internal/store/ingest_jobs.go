package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
)

// Выполнение продолжений на worker с арендой, повтором после ошибки и возвратом после рестарта.
func (p *Postgres) RunIngestJobs(ctx context.Context, process func(context.Context, uint64) error, log zerolog.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var id, attempt int64
		var item uint64
		err := p.pool.QueryRow(ctx, `WITH next AS (
    SELECT job_id FROM ingest_jobs WHERE available_at<=now()
    ORDER BY available_at,job_id LIMIT 1 FOR UPDATE SKIP LOCKED)
   UPDATE ingest_jobs j SET attempt=j.attempt+1, available_at=now()+interval '1 minute'
   FROM next WHERE j.job_id=next.job_id RETURNING j.job_id,j.itemid,j.attempt`).Scan(&id, &item, &attempt)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				log.Error().Err(err).Msg("claim ingest job")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			continue
		}
		jobCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = process(jobCtx, item)
		cancel()
		if err != nil {
			log.Warn().Err(err).Int64("job", id).Msg("retry ingest job")
			continue
		}
		if _, err = p.pool.Exec(ctx, `DELETE FROM ingest_jobs WHERE job_id=$1 AND attempt=$2`, id, attempt); err != nil && ctx.Err() == nil {
			log.Error().Err(err).Msg("finish ingest job")
		}
	}
}
