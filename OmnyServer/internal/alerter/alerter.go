package alerter

import (
	"context"
	"errors"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

const (
	defaultMaxRetries = 5
	defaultBackoff    = 30 * time.Second
	defaultBatch      = 100
	defaultInterval   = 5 * time.Second
	sqlBudget         = 3 * time.Second
)

type Alerter struct {
	sender        func(model.MediaType) (notification.Sender, error)
	store         store.Store
	log           zerolog.Logger
	engine        *EscalationEngine
	ttl, interval time.Duration
}

func New(st store.Store, log zerolog.Logger) *Alerter {
	return &Alerter{store: st, log: log, engine: NewEscalationEngine(st), ttl: time.Minute, interval: defaultInterval}
}

func (a *Alerter) Run(ctx context.Context) {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.processPending(ctx)
		}
	}
}

func (a *Alerter) processPending(ctx context.Context) {
	for range defaultBatch {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		claim, cancel := context.WithTimeout(ctx, min(sqlBudget, a.ttl/4))
		d, err := a.store.ClaimDelivery(claim, a.ttl)
		cancel()
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			a.report(d, 0, "claim", err)
			return
		}
		a.deliver(ctx, d, start)
	}
}

func (a *Alerter) report(d store.Delivery, step int, stage string, err error) {
	class := "storage"
	switch {
	case errors.Is(err, store.ErrOpeningClosed):
		class = "closed"
	case errors.Is(err, store.ErrLeaseLost):
		class = "lease_lost"
	case errors.Is(err, store.ErrCommitUnknown):
		class = "commit_unknown"
	case errors.Is(err, store.ErrConflict):
		class = "conflict"
	case errors.Is(err, context.DeadlineExceeded):
		class = "timeout"
	case errors.Is(err, context.Canceled):
		class = "cancelled"
	case err == nil:
		class = stage
	}
	a.log.Warn().Uint64("alertid", d.AlertID).Uint64("eventid", d.EventID).Int("attempt", d.Retries+1).Int("step", step).Str("stage", stage).Str("class", class).Msg("alert delivery")
}

func (a *Alerter) deliver(parent context.Context, d store.Delivery, start time.Time) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	work, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	done := make(chan error, 1)
	finish := make(chan struct{})
	go func() {
		err := a.renew(work, d, start, finish)
		if err != nil {
			stop(err)
		}
		done <- err
	}()
	result, err := a.attempt(work, d)
	close(finish)
	if leaseErr := <-done; leaseErr != nil {
		// Shutdown may interrupt an in-flight renewal after Send returned.
		// FinishDelivery still checks the original generation and deadline.
		if parent.Err() == nil || !errors.Is(leaseErr, context.Canceled) || result.Outcome == 0 {
			a.report(d, result.Step, "renew", leaseErr)
			return
		}
	}
	if err == nil && work.Err() != nil && result.Outcome == 0 {
		err = work.Err()
	}
	if err != nil {
		a.report(d, result.Step, "attempt", err)
		return
	}
	// An acknowledged result may outlive shutdown, but never its database lease.
	final, cancelFinal := context.WithTimeout(context.WithoutCancel(parent), sqlBudget)
	defer cancelFinal()
	if err = a.store.FinishDelivery(final, d, result); err != nil {
		a.report(d, result.Step, "finish", err)
		if errors.Is(err, store.ErrCommitUnknown) {
			read, cancelRead := context.WithTimeout(context.WithoutCancel(parent), sqlBudget)
			defer cancelRead()
			recorded, e := a.store.DeliveryRecorded(read, d)
			if e != nil {
				a.report(d, result.Step, "reconcile", e)
				return
			}
			a.log.Info().Uint64("alertid", d.AlertID).Bool("recorded", recorded).Msg("delivery receipt check")
			if !recorded {
				// Only retry the database transaction, under the original generation.
				if err := a.store.FinishDelivery(read, d, result); err != nil {
					a.report(d, result.Step, "finish_retry", err)
				}
			}
		}
	}
}

// Use the start of each SQL request as a conservative local lease origin.
// A slow renewal must fail before the database can hand the alert to another worker.
func (a *Alerter) renew(ctx context.Context, d store.Delivery, start time.Time, finish <-chan struct{}) error {
	for {
		deadline := start.Add(a.ttl * 3 / 4)
		timer := time.NewTimer(time.Until(start.Add(a.ttl / 3)))
		select {
		case <-finish:
			timer.Stop()
			return nil
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		start = time.Now()
		if !start.Before(deadline) {
			return store.ErrLeaseLost
		}
		renew, cancel := context.WithTimeout(ctx, min(time.Until(deadline), sqlBudget))
		err := a.store.RenewDelivery(renew, d, a.ttl)
		cancel()
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return store.ErrLeaseLost
		}
	}
}
