package agent

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

const (
	activeWorkers  = 4
	collectionTick = time.Second
)

type candidate struct {
	key      string
	revision uint64
}

func (e *checkEntry) nextStart() time.Time {
	last := e.lastSent
	if e.unsupportedAt.After(last) {
		last = e.unsupportedAt
	}
	if last.IsZero() {
		return time.Time{}
	}
	return last.Add(e.interval)
}

func (e *checkEntry) due(now time.Time) bool {
	return !now.Before(e.nextStart())
}

// Count only complete intervals behind the single outstanding request.
func (e *checkEntry) missedPeriods(now time.Time) int64 {
	if e.dueSince.IsZero() {
		e.dueSince = e.nextStart()
		if e.dueSince.IsZero() {
			e.dueSince = now
		}
	}
	n := now.Sub(e.dueSince) / e.interval
	e.dueSince = e.dueSince.Add(n * e.interval)
	return int64(n)
}

func (s *Scheduler) current(c candidate) bool {
	i, ok := s.index[c.key]
	return ok && s.checks[i].revision == c.revision
}

type collectionStats struct {
	missed                                     int64
	pending, busy, saturated                   int
	timeout, unsupported, failed, stale, write int
}

func (s *Scheduler) report(c collectionStats) {
	if c == (collectionStats{}) {
		return
	}
	s.log.Warn().Int64("missed", c.missed).Int("pending", c.pending).Int("busy", c.busy).Int("saturated", c.saturated).
		Int("timeout", c.timeout).Int("unsupported", c.unsupported).Int("failed", c.failed).
		Int("stale", c.stale).Int("write", c.write).Msg("active checks")
}

type scheduledCheck struct {
	candidate
	at time.Time
}

// checkWindow contains at most one future wakeup per key until the next scan.
// A single timer serves the entire window. A one-shot collect has no timer.
type checkWindow []scheduledCheck

func (w checkWindow) arm(timer *time.Timer) <-chan time.Time {
	if timer == nil || len(w) == 0 {
		return nil
	}
	timer.Reset(time.Until(w[0].at))
	return timer.C
}

func (w checkWindow) enqueueDue(queue []candidate, now time.Time) ([]candidate, checkWindow) {
	for len(w) > 0 && !w[0].at.After(now) {
		queue = append(queue, w[0].candidate)
		w = w[1:]
	}
	return queue, w
}

// Retain the FIFO order of checks waiting for a worker across ticks and refreshes.
func (s *Scheduler) ready(queue []candidate, stats *collectionStats) ([]candidate, checkWindow) {
	s.mu.Lock()
	for key, done := range s.busy {
		select {
		case <-done:
			delete(s.busy, key)
		default:
		}
	}
	now := time.Now()
	queued := make(map[string]bool, len(queue))
	pending := queue[:0]
	var upcoming checkWindow
	horizon := now.Add(collectionTick)
	for _, c := range queue {
		if s.current(c) && s.checks[s.index[c.key]].due(now) {
			pending = append(pending, c)
			queued[c.key] = true
		}
	}
	stats.pending += len(pending)
	for i := range s.checks {
		e := &s.checks[i]
		if at := e.nextStart(); at.After(now) {
			// Snapshot just the next tick window. Sub-second intervals retain
			// the legacy tick granularity instead of triggering a tight loop.
			if e.interval >= collectionTick && !at.After(horizon) {
				upcoming = append(upcoming, scheduledCheck{candidate{e.item.Key, e.revision}, at})
			}
			continue
		}
		stats.missed += e.missedPeriods(now)
		if queued[e.item.Key] {
			continue
		}
		if _, ok := s.busy[e.item.Key]; ok {
			stats.busy++
			continue
		}
		pending = append(pending, candidate{e.item.Key, e.revision})
	}
	s.mu.Unlock()
	// Sort the detached snapshot outside the schedule lock. Ties keep plan order.
	slices.SortStableFunc(upcoming, func(a, b scheduledCheck) int { return a.at.Compare(b.at) })
	return pending, upcoming
}

func (s *Scheduler) collect(ctx context.Context) { s.dispatch(ctx, nil) }

type checkResult uint8

const (
	accepted checkResult = iota
	cancelled
	noData
	timedOut
	unsupportedKey
	pluginFailed
	staleResult
	writeFailed
)

type completion struct {
	key     string
	done    <-chan struct{}
	outcome checkResult
}

// A nil ticker runs a single pass. Only admitted calls get a waiter.
func (s *Scheduler) dispatch(ctx context.Context, ticks <-chan time.Time) {
	var stats collectionStats
	nextReport := time.Now().Add(time.Minute)
	finished := make(chan completion, activeWorkers)
	running := 0
	var deferred []candidate
	queue, upcoming := s.ready(nil, &stats)
	var timer *time.Timer
	if ticks != nil {
		timer = time.NewTimer(collectionTick)
		defer timer.Stop()
	}
	wake := upcoming.arm(timer)
	for {
		for running < activeWorkers && len(queue) > 0 && ctx.Err() == nil {
			c := queue[0]
			queue = queue[1:]
			switch s.startCheck(ctx, c, finished, &stats) {
			case admitted:
				running++
			case saturated:
				deferred = append(deferred, c)
				stats.saturated++
			}
		}
		if !time.Now().Before(nextReport) {
			s.report(stats)
			stats = collectionStats{}
			nextReport = time.Now().Add(time.Minute)
		}
		if ctx.Err() != nil {
			ticks, wake = nil, nil
		}
		if ticks == nil && running == 0 {
			s.report(stats)
			return
		}
		var stop <-chan struct{}
		if ticks != nil {
			stop = ctx.Done()
		}
		select {
		case <-stop:
			ticks = nil
		case <-ticks:
			queue, upcoming = s.ready(append(deferred, queue...), &stats)
			deferred = nil
			wake = upcoming.arm(timer)
		case <-wake:
			// startCheck revalidates the assignment and delay before admission.
			queue, upcoming = upcoming.enqueueDue(queue, time.Now())
			wake = upcoming.arm(timer)
		case result := <-finished:
			running--
			s.mu.Lock()
			select {
			case <-result.done:
				delete(s.busy, result.key)
			default:
				s.busy[result.key] = result.done
			}
			s.mu.Unlock()
			switch result.outcome {
			case timedOut:
				stats.timeout++
			case unsupportedKey:
				stats.unsupported++
			case pluginFailed:
				stats.failed++
			case staleResult:
				stats.stale++
			case writeFailed:
				stats.write++
			}
		}
	}
}

type admission uint8

const (
	skipped admission = iota
	admitted
	saturated
)

func (s *Scheduler) startCheck(parent context.Context, c candidate, finished chan<- completion, stats *collectionStats) admission {
	s.mu.Lock()
	defer s.mu.Unlock()
	if parent.Err() != nil || !s.current(c) {
		return skipped
	}
	e := &s.checks[s.index[c.key]]
	if _, busy := s.busy[c.key]; busy || !e.due(time.Now()) {
		return skipped
	}
	ctx, cancel := context.WithTimeout(parent, s.checkTimeout)
	call, err := s.registry.TryStart(ctx, c.key)
	if call == nil {
		cancel()
		switch {
		case parent.Err() != nil:
			return skipped
		case errors.Is(err, plugin.ErrUnsupported):
			e.dueSince = time.Time{}
			e.unsupportedAt = time.Now()
			stats.unsupported++
			s.store.MetricLost()
		case err == nil:
			return saturated
		}
		return skipped
	}
	e.dueSince = time.Time{}
	e.lastSent = time.Now()
	s.busy[c.key] = nil
	go func() {
		outcome := s.finishCheck(parent, ctx, cancel, c, call)
		finished <- completion{c.key, call.Done(), outcome}
	}()
	return admitted
}

func (s *Scheduler) finishCheck(parent, ctx context.Context, cancel context.CancelFunc, c candidate, call *plugin.Call) checkResult {
	value, err := call.Wait(ctx)
	// Accept under the same lock that publishes schedule changes.
	s.mu.Lock()
	now := time.Now()
	outcome := checkOutcome(parent, ctx, now, err)
	if outcome == accepted && !s.current(c) {
		outcome = staleResult
	}
	s.mu.Unlock()
	cancel()
	if outcome == accepted {
		id := sampleID()
		d := protocol.AgentData{Host: s.hostname, Key: c.key, Value: value, Clock: now.Unix(), NS: int64(now.Nanosecond()), SampleID: id}
		if err = enqueue(parent, s.store, s.hostname, "agent data", id, d, nil, 0); err != nil {
			outcome = writeFailed
			if parent.Err() != nil && (errors.Is(err, parent.Err()) || errors.Is(err, sql.ErrTxDone)) {
				outcome = cancelled
			}
		}
	}
	if outcome == timedOut || outcome == unsupportedKey || outcome == pluginFailed || outcome == writeFailed {
		s.store.MetricLostFor(err)
	}
	return outcome
}

func checkOutcome(parent, ctx context.Context, now time.Time, err error) checkResult {
	if deadline, ok := parent.Deadline(); parent.Err() != nil || ok && !now.Before(deadline) {
		return cancelled
	}
	if deadline, ok := ctx.Deadline(); ok && !now.Before(deadline) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return timedOut
	}
	if errors.Is(err, plugin.ErrNoData) {
		return noData
	}
	if errors.Is(err, plugin.ErrUnsupported) {
		return unsupportedKey
	}
	if err != nil {
		return pluginFailed
	}
	return accepted
}
