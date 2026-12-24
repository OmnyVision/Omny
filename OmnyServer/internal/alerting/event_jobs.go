package alerting

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/store"
)

type JobStore interface {
	ClaimAlertJob(context.Context) (store.AlertJob, error)
	PlanAlertJob(context.Context, store.AlertJob, store.Planner) ([]string, error)
	EnqueueAlert(context.Context, store.AlertJob, string) (bool, error)
	RetryAlertJob(context.Context, store.AlertJob, string, time.Duration) error
}

func retryDelay(attempt int64) time.Duration {
	return time.Second<<min(max(attempt-1, 0), 8) + rand.N(time.Second)
}

func ProcessNext(parent context.Context, db JobStore, log zerolog.Logger) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	j, err := db.ClaimAlertJob(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	reason := "planning"
	planner := PlanOpening
	if j.RecoveryOf != 0 {
		planner = PlanRecovery
	}
	keys, err := db.PlanAlertJob(ctx, j, planner)
	if err == nil {
		reason = "enqueue"
		for _, key := range keys {
			opCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			done, e := db.EnqueueAlert(opCtx, j, key)
			stop()
			if e != nil {
				err = errors.Join(err, e)
			} else if done {
				return true, nil
			}
			if ctx.Err() != nil {
				err = errors.Join(err, ctx.Err())
				break
			}
		}
	}
	if err == nil {
		return true, nil
	}
	var failure *planningError
	var sqlErr *pgconn.PgError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		reason += "_timeout"
	case errors.As(err, &failure):
		reason = failure.stage
	case errors.Is(err, context.DeadlineExceeded):
		reason += "_timeout"
	case errors.Is(err, pgx.ErrNoRows):
		reason += "_missing"
	case errors.Is(err, store.ErrConflict):
		reason += "_conflict"
	case errors.As(err, &sqlErr) && (sqlErr.Code == "40001" || sqlErr.Code == "40P01"):
		reason += "_transaction_retry"
	case errors.As(err, &sqlErr) && sqlErr.Code == "23503":
		reason += "_foreign_key"
	}
	delay := retryDelay(j.Attempt)
	retryCtx, stop := context.WithTimeout(parent, 3*time.Second)
	defer stop()
	retryErr := db.RetryAlertJob(retryCtx, j, reason, delay)
	log.Warn().Uint64("eventid", j.EventID).Uint64("recovery_of", j.RecoveryOf).
		Int64("attempt", j.Attempt).Str("reason", reason).Dur("age", time.Since(j.Created)).
		Dur("delay", delay).Bool("scheduled", retryErr == nil).Msg("retry event notification")
	return true, errors.Join(err, retryErr)
}

func Run(ctx context.Context, db JobStore, log zerolog.Logger) {
	var failures int64
	for ctx.Err() == nil {
		claimed, err := ProcessNext(ctx, db, log)
		if claimed {
			failures = 0
			continue
		}
		delay := time.Second
		if err != nil {
			failures++
			delay = retryDelay(min(failures, 5))
			log.Warn().Dur("delay", delay).Msg("cannot claim event notification")
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
