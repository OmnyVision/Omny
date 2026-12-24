package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
)

type dependentJob struct {
	input, target, version int64
	value                  model.HistoryValue
	path                   []int64
}

// Try a bounded prefix of dependent_ready first. A candidate must still
// be first in dependent_order, even if its predecessor is delayed or locked.
// If none can be locked, skip long tails by seeking once per target.
const claimDependentSQL = `WITH RECURSIVE heads AS (
 (SELECT target_id,input_id,available_at FROM dependent_work
  WHERE outcome IS NULL ORDER BY target_id,input_id LIMIT 1)
 UNION ALL
 SELECT next.* FROM heads h CROSS JOIN LATERAL (
  SELECT target_id,input_id,available_at FROM dependent_work
  WHERE outcome IS NULL AND target_id>h.target_id
  ORDER BY target_id,input_id LIMIT 1
 ) next
), candidates AS (
 SELECT r.target_id,r.input_id FROM (
  SELECT target_id,input_id FROM dependent_work
  WHERE outcome IS NULL AND available_at<=now()
  ORDER BY available_at,input_id LIMIT 8
 ) r
 WHERE r.input_id=(
  SELECT input_id FROM dependent_work
  WHERE target_id=r.target_id AND outcome IS NULL ORDER BY input_id LIMIT 1
 )
 UNION ALL
 (SELECT target_id,input_id FROM heads WHERE available_at<=now()
  ORDER BY available_at,input_id,target_id)
), claimed AS (
 SELECT w.* FROM candidates ready CROSS JOIN LATERAL (
  SELECT input_id,target_id,rule_version FROM dependent_work
  WHERE target_id=ready.target_id AND input_id=ready.input_id
    AND outcome IS NULL AND available_at<=now()
  FOR UPDATE SKIP LOCKED
 ) w LIMIT 1
)
SELECT w.input_id,w.target_id,w.rule_version,i.payload,i.path
FROM claimed w JOIN dependent_inputs i USING(input_id)`

func (j *dependentJob) claim(ctx context.Context, tx pgx.Tx) error {
	return tx.QueryRow(ctx, claimDependentSQL).Scan(&j.input, &j.target, &j.version, &j.value, &j.path)
}

func (j dependentJob) finish(ctx context.Context, tx pgx.Tx, outcome string) error {
	if err := oneRow(tx.Exec(ctx, `UPDATE dependent_work SET attempt=attempt+1,outcome=$3,reason=''
 WHERE input_id=$1 AND target_id=$2 AND outcome IS NULL`, j.input, j.target, outcome)); err != nil {
		return err
	}
	return oneRow(tx.Exec(ctx, `UPDATE dependent_inputs SET remaining=remaining-1,
 payload=CASE WHEN remaining>1 THEN payload END,path=CASE WHEN remaining>1 THEN path END
 WHERE input_id=$1 AND remaining>0`, j.input))
}

// Roll back intermediate state even for a terminal drop. The outer transaction
// keeps its row lock until the outcome (or a database retry) is durable.
func (j dependentJob) run(ctx context.Context, tx pgx.Tx) error {
	step, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	outcome, err := j.apply(ctx, step)
	if err == nil && outcome == "stored" {
		if err = step.Commit(ctx); err != nil {
			return err
		}
	} else if rollback := step.Rollback(ctx); rollback != nil {
		return rollback
	}
	if err != nil {
		if retry := oneRow(tx.Exec(ctx, `UPDATE dependent_work SET attempt=attempt+1,reason='storage',
 available_at=clock_timestamp()+interval '1 second'*(1<<least(attempt,8)::int)
 WHERE input_id=$1 AND target_id=$2 AND outcome IS NULL`, j.input, j.target)); retry != nil {
			return retry
		}
		return nil
	}
	return j.finish(ctx, tx, outcome)
}

// ProcessDependent applies one edge. After an ambiguous COMMIT the next claim
// sees either the whole result or the still pending edge.
func (p *Postgres) ProcessDependent(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	var job dependentJob
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := job.claim(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit=on;SET LOCAL statement_timeout='3s'"); err != nil {
			return err
		}
		return job.run(ctx, tx)
	})
	if job.input == 0 && errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return job.input != 0, err
}

func (p *Postgres) RunDependentJobs(ctx context.Context, log zerolog.Logger) {
	for ctx.Err() == nil {
		claimed, err := p.ProcessDependent(ctx)
		if err == nil && claimed {
			continue
		}
		if err != nil && ctx.Err() == nil {
			log.Warn().Msg("dependent transaction failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
