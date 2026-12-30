package agent

import (
	"context"
	"errors"
	"time"

	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

const (
	maxBatches    = 8
	drainWindow   = 500 * time.Millisecond
	minDrainPause = 10 * time.Millisecond
)

var errAdmissionChanged = errors.New("delivery admission changed")

func (s *Scheduler) runDelivery(ctx context.Context, kind string) {
	for ctx.Err() == nil {
		start := time.Now()
		budgetExhausted, err := s.drain(ctx, kind, maxBatches, start.Add(drainWindow))
		if err != nil && ctx.Err() == nil {
			s.log.Warn().Err(err).Str("kind", kind).Msg("delivery failed")
		}
		// Only a productive, budget-limited pass earns credit for elapsed time.
		// Failures and idle queues always get a fresh interval after completion.
		pause := time.Second
		if budgetExhausted {
			pause = max(minDrainPause, time.Second-time.Since(start))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func (s *Scheduler) drain(ctx context.Context, kind string, limit int, until time.Time) (budgetExhausted bool, err error) {
	for i := 0; i < limit && time.Now().Before(until); i++ {
		more, err := s.deliverBatch(ctx, kind)
		if err != nil || !more {
			return false, err
		}
		budgetExhausted = true
	}
	return budgetExhausted, nil
}

func (s *Scheduler) deliver(ctx context.Context, kind string) error {
	_, err := s.deliverBatch(ctx, kind)
	return err
}

func (s *Scheduler) deliverBatch(ctx context.Context, kind string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	exchange, allowed := s.transport(kind)
	if exchange == nil {
		return false, nil
	}
	d, budget := envelope(s.hostname, kind, sampleID())
	batch, err := s.store.NextBatch(ctx, kind, budget, allowed.prefix)
	if err != nil && ctx.Err() == nil {
		s.observeFailure(kind, "storage_error")
	}
	if err != nil || len(batch.Records) == 0 {
		return false, err
	}
	d.beforeWrite = func() error {
		if current, now := s.transport(kind); current == nil || now != allowed {
			return errAdmissionChanged
		}
		return ctx.Err()
	}
	if err := d.beforeWrite(); err != nil {
		return stopDelivery(err)
	}
	if err := s.store.Attempt(ctx, batch.Records); err != nil {
		if ctx.Err() == nil {
			s.observeFailure(kind, "storage_error")
		}
		return false, err
	}
	for _, r := range batch.Records {
		d.Data = append(d.Data, r.Payload)
	}
	// Attempt is durable even if admission changes. Keep its backoff.
	if err := d.beforeWrite(); err != nil {
		return stopDelivery(err)
	}
	var ack protocol.InfoResponse
	started := time.Now()
	if err := exchange(d, &ack); err != nil {
		if ctx.Err() == nil && !errors.Is(err, errAdmissionChanged) {
			s.observeFailure(kind, exchangeReason(err))
		}
		return stopDelivery(err)
	}
	removed, err := s.store.ApplyDelivery(ctx, d.Batch, batch.Records, ack, started)
	if ctx.Err() == nil {
		s.observeFailure(kind, ackReason(ack, len(batch.Records), err))
	}
	return batch.Stop != outbox.Exhausted && removed > 0, err
}

// A schedule change is a normal end of this wake-up, just like no route.
func stopDelivery(err error) (bool, error) {
	if errors.Is(err, errAdmissionChanged) {
		return false, nil
	}
	return false, err
}
