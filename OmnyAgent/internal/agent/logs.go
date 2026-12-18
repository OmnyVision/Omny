package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

type LogCollector struct {
	scheduler *Scheduler
	store     *outbox.Store
	host      string
	sources   []*logtail.CursorReader
	log       zerolog.Logger
}

func NewLogCollector(cfg config.Config, log zerolog.Logger, store *outbox.Store) *LogCollector {
	c := &LogCollector{store: store, host: cfg.Hostname, log: log}
	for _, src := range cfg.Logs.Sources {
		c.sources = append(c.sources, logtail.NewCursorReader(cfg.Hostname, src.Path, src.Name, store, sampleID))
	}
	return c
}
func (s *Scheduler) LogCollector(cfg config.Config, log zerolog.Logger, store *outbox.Store) *LogCollector {
	c := NewLogCollector(cfg, log, store)
	c.scheduler = s
	return c
}
func (c *LogCollector) Run(ctx context.Context) {
	defer c.Close()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		for _, s := range c.sources {
			c.collectSource(ctx, s)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// A quota error leaves the cursor on the first unqueued line for the next tick.
func (c *LogCollector) collectSource(ctx context.Context, s *logtail.CursorReader) {
	err := c.read(ctx, s)
	key := s.Name + "\x00" + s.Path
	switch {
	case errors.Is(err, outbox.ErrQueueQuota):
		c.store.SetLogPause(key, outbox.ErrQueueQuota)
	case errors.Is(err, outbox.ErrLogQuota):
		c.store.SetLogPause(key, outbox.ErrLogQuota)
	default:
		c.store.SetLogPause(key, nil)
		if err != nil && ctx.Err() == nil {
			s.Close()
			c.store.SourceError()
			c.log.Warn().Err(err).Str("path", s.Path).Msg("log collection paused")
		}
	}
}

func (c *LogCollector) Close() {
	for _, s := range c.sources {
		s.Close()
	}
}

func (c *LogCollector) read(ctx context.Context, s *logtail.CursorReader) error {
	return c.readAt(ctx, s, time.Now)
}

func (c *LogCollector) readAt(ctx context.Context, s *logtail.CursorReader, clock func() time.Time) error {
	// ReadNew stops on a refused line. Only its first callback can be a retry.
	first := true
	return s.ReadNew(ctx, func(pos outbox.Position, end int64, msg string) error {
		now := clock()
		deferred := false
		if first {
			first = false
			observed, err := c.store.DeferredLogTime(ctx, pos)
			switch {
			case err == nil:
				now, deferred = observed, true
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		generateID := sampleID
		if c.scheduler != nil {
			generateID = c.scheduler.logID
		}
		id := generateID()
		entry := protocol.LogEntry{SampleID: id, Host: c.host, Source: s.Name, Message: msg, Severity: logtail.DetectSeverity(msg), Clock: now.Unix(), NS: int64(now.Nanosecond())}
		err := enqueue(ctx, c.store, c.host, "log data", id, entry, &pos, end)
		if !deferred && (errors.Is(err, outbox.ErrLogQuota) || errors.Is(err, outbox.ErrQueueQuota)) {
			if saveErr := c.store.RememberLogTime(ctx, pos, now); saveErr != nil {
				return saveErr
			}
		}
		if errors.Is(err, outbox.ErrRecordTooLarge) {
			next := pos
			next.Offset = end
			return c.store.Advance(ctx, pos, next, "record_too_large")
		}
		return err
	})
}
