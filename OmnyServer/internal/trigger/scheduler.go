package trigger

import (
	"context"
	"errors"
	"time"

	"omny.dev/server/internal/store"
)

const triggerBatchSize = 32

// SetClock must be called before starting workers.
func (e *Engine) SetClock(clock func() time.Time) { e.clock = clock }

func (e *Engine) publish(c store.TriggerCheck) {
	if e.broadcast == nil {
		return
	}
	if pr := c.Opened; pr.EventID != 0 {
		e.broadcast("problems", pr)
		e.broadcast("events", map[string]any{"eventid": pr.EventID, "value": 1, "name": pr.Name, "severity": pr.Severity})
	} else if c.Recovered != 0 {
		e.broadcast("problems", map[string]any{"objectid": c.ID, "recovered": true})
		e.broadcast("events", map[string]any{"objectid": c.ID, "value": 0, "name": c.Name})
	}
}

func (e *Engine) check(ctx context.Context, id uint64) (bool, error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := e.store.CheckTrigger(ctx, id, e.clock)
	if err == nil {
		e.publish(c)
	}
	event := e.log.Debug()
	if err != nil || c.Reason == "invalid_rule" || c.Reason == "missing_item" {
		event = e.log.Warn()
	}
	if c.ID != 0 || err != nil {
		event.Uint64("triggerid", c.ID).Str("reason", c.Reason).Bool("failed", err != nil).Dur("lag", c.Lag).Dur("elapsed", time.Since(start)).Msg("trigger evaluation")
	}
	return c.ID != 0, err
}

// ProcessDue handles a bounded batch with at most one connection at a time.
func (e *Engine) ProcessDue(ctx context.Context) (int, error) {
	seed, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := e.store.SeedTriggers(seed)
	cancel()
	if err != nil {
		return 0, err
	}
	var failures error
	for n := 0; n < triggerBatchSize; n++ {
		found, err := e.check(ctx, 0)
		failures = errors.Join(failures, err)
		if !found {
			return n, failures
		}
	}
	return triggerBatchSize, failures
}

func (e *Engine) Run(ctx context.Context) {
	delay := time.Duration(0)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		n, err := e.ProcessDue(ctx)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return
			}
			e.log.Warn().Int("processed", n).Msg("trigger scheduler retry")
			delay = time.Second
		case n == triggerBatchSize:
			delay = 10 * time.Millisecond
		default:
			delay = 250 * time.Millisecond
		}
	}
}
