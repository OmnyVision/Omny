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

func (e *Engine) check(ctx context.Context, id uint64, visited ...uint64) (uint64, error) {
	start := time.Now()
	c, err := e.store.CheckTrigger(ctx, id, e.clock, visited...)
	if err == nil {
		e.publish(c)
	}
	event := e.log.Debug()
	if err != nil || c.ClockRollback > 0 || c.Reason == "invalid_rule" || c.Reason == "missing_item" {
		event = e.log.Warn()
	}
	if c.ID != 0 || err != nil {
		event.Uint64("triggerid", c.ID).Str("reason", c.Reason).Bool("failed", err != nil).Dur("clock_rollback", c.ClockRollback).Dur("lag", c.Lag).Dur("elapsed", time.Since(start)).Msg("trigger evaluation")
	}
	return c.ID, err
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
	visited := make([]uint64, 0, triggerBatchSize)
	for len(visited) < triggerBatchSize {
		if ctx.Err() != nil {
			return len(visited), errors.Join(failures, ctx.Err())
		}
		id, err := e.check(ctx, 0, visited...)
		if err != nil {
			failures = errors.Join(failures, err)
		}
		if id == 0 {
			break
		}
		visited = append(visited, id)
	}
	return len(visited), failures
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
