package agent

import (
	"context"
	"time"

	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
)

const (
	maxRetryDelay   = 8 * time.Second
	releaseInterval = 250 * time.Millisecond
)

type logPause struct {
	reason error
	seen   outbox.Releases
	next   time.Time
	delay  time.Duration
}

func (p logPause) released(now outbox.Releases) bool {
	if p.reason == outbox.ErrLogQuota {
		return now.Logs != p.seen.Logs
	}
	return now.Queue != p.seen.Queue
}

func (c *LogCollector) Run(ctx context.Context) {
	defer c.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	paused := make(map[*logtail.CursorReader]logPause)
	first := 0
	poll := func(releasedOnly bool) {
		for i := range c.sources {
			if ctx.Err() != nil {
				return
			}
			src := c.sources[(first+i)%len(c.sources)]
			p, blocked := paused[src]
			now := time.Now()
			// Sample before admission so a concurrent commit cannot be lost while
			// publishing the pause. A stale signal alone never triggers another read.
			seen := c.store.Releases()
			if releasedOnly {
				if !blocked || !p.released(seen) {
					continue
				}
			} else if blocked && now.Before(p.next) {
				continue
			}
			reason := c.collectSource(ctx, src)
			if reason == nil {
				delete(paused, src)
				continue
			}
			delay := min(maxRetryDelay, max(time.Second, 2*p.delay))
			paused[src] = logPause{reason, seen, now.Add(delay), delay}
		}
		if len(c.sources) > 0 {
			first = (first + 1) % len(c.sources)
		}
	}
	poll(false)
	wake := c.store.SpaceAvailable()
	var batch <-chan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll(false)
		case <-wake:
			if len(paused) > 0 {
				// Stop consuming notifications while coalescing a burst of ACKs.
				wake = nil
				batch = time.After(releaseInterval)
			}
		case <-batch:
			batch = nil
			wake = c.store.SpaceAvailable()
			poll(true)
		}
	}
}
