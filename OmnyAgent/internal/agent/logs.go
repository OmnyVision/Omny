package agent

import (
	"context"
	"errors"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

type LogCollector struct {
	store   *outbox.Store
	host    string
	sources []*logtail.CursorReader
	log     zerolog.Logger
}

func NewLogCollector(cfg config.Config, log zerolog.Logger, store *outbox.Store) *LogCollector {
	c := &LogCollector{store: store, host: cfg.Hostname, log: log}
	for _, src := range cfg.Logs.Sources {
		c.sources = append(c.sources, logtail.NewCursorReader(cfg.Hostname, src.Path, src.Name, store, sampleID))
	}
	return c
}
func (c *LogCollector) Run(ctx context.Context) {
	defer c.Close()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		for _, s := range c.sources {
			if err := c.read(ctx, s); err != nil {
				s.Close()
				c.store.SourceError()
				c.log.Warn().Err(err).Str("path", s.Path).Msg("log collection paused")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (c *LogCollector) Close() {
	for _, s := range c.sources {
		s.Close()
	}
}

func (c *LogCollector) read(ctx context.Context, s *logtail.CursorReader) error {
	return s.ReadNew(ctx, func(pos outbox.Position, end int64, msg string) error {
		now := time.Now()
		id := sampleID()
		entry := protocol.LogEntry{SampleID: id, Host: c.host, Source: s.Name, Message: msg, Severity: logtail.DetectSeverity(msg), Clock: now.Unix(), NS: int64(now.Nanosecond())}
		err := enqueue(ctx, c.store, c.host, "log data", id, entry, &pos, end)
		if errors.Is(err, outbox.ErrRecordTooLarge) {
			next := pos
			next.Offset = end
			return c.store.Advance(ctx, pos, next, "record_too_large")
		}
		return err
	})
}
