package agent

import (
	"context"
	"errors"
	"os"
	"syscall"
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
	warned    map[*logtail.CursorReader]time.Time
}

func NewLogCollector(cfg config.Config, log zerolog.Logger, store *outbox.Store) *LogCollector {
	c := &LogCollector{store: store, host: cfg.Hostname, log: log}
	// Exact repeats already share one durable cursor. Give it one owner.
	keys := make(map[string]bool)
	paths := make(map[string]bool)
	files := make(map[[2]uint64]bool)
	var duplicate, shared, alias int
	for _, src := range cfg.Logs.Sources {
		key := src.Name + "\x00" + src.Path
		if keys[key] {
			duplicate++
			continue
		}
		keys[key] = true
		if paths[src.Path] {
			shared++
		} else if info, err := os.Stat(src.Path); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
				id := [2]uint64{uint64(st.Dev), uint64(st.Ino)}
				if files[id] {
					alias++
				}
				files[id] = true
			}
		}
		paths[src.Path] = true
		c.sources = append(c.sources, logtail.NewCursorReader(cfg.Hostname, src.Path, src.Name, store, sampleID))
	}
	if duplicate+shared+alias != 0 {
		log.Warn().Int("repeated_sources", duplicate).Int("shared_paths", shared).Int("aliased_files", alias).Msg("repeated log sources share a cursor only for identical names and paths")
	}
	return c
}
func (s *Scheduler) LogCollector(cfg config.Config, log zerolog.Logger, store *outbox.Store) *LogCollector {
	c := NewLogCollector(cfg, log, store)
	c.scheduler = s
	return c
}

// Forced reads and scheduled reads publish exactly the same pause state.
func (c *LogCollector) collectSource(ctx context.Context, s *logtail.CursorReader) error {
	wasUnlinked := s.UnlinkedAtEOF()
	err := c.read(ctx, s)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.UnlinkedAtEOF() != wasUnlinked {
		event := c.log.Info().Str("path", s.Path)
		if wasUnlinked {
			event.Msg("deleted log EOF wait ended after rotation or retirement")
		} else {
			event.Msg("waiting for late writes to deleted log at EOF")
		}
	}
	var reason error
	switch {
	case errors.Is(err, outbox.ErrQueueQuota):
		reason = outbox.ErrQueueQuota
	case errors.Is(err, outbox.ErrLogQuota):
		reason = outbox.ErrLogQuota
	case err != nil:
		c.store.SourceError()
		if time.Since(c.warned[s]) >= time.Minute {
			if c.warned == nil {
				c.warned = make(map[*logtail.CursorReader]time.Time)
			}
			c.warned[s] = time.Now()
			c.log.Warn().Err(err).Str("path", s.Path).Msg("log collection paused")
		}
	}
	c.store.SetLogPause(s.Name+"\x00"+s.Path, reason)
	return reason
}

func (c *LogCollector) Close() {
	for _, s := range c.sources {
		s.Close()
		c.store.SetLogPause(s.Name+"\x00"+s.Path, nil)
	}
}

func (c *LogCollector) read(ctx context.Context, s *logtail.CursorReader) error {
	return c.readAt(ctx, s, time.Now)
}

func (c *LogCollector) readAt(ctx context.Context, s *logtail.CursorReader, clock func() time.Time) error {
	return s.ReadNew(ctx, func(line logtail.Line) error {
		pos := line.Boundary.From
		msg := line.Message()
		length := line.End - pos.Offset
		prev := line.Previous
		deferred := !prev.Time.IsZero() && (prev.Length == 0 || prev.Length == length && prev.Digest == line.Digest())
		now := clock()
		if deferred {
			now = prev.Time
		}
		generateID := sampleID
		if c.scheduler != nil {
			generateID = c.scheduler.logID
		}
		id := generateID()
		entry := protocol.LogEntry{SampleID: id, Host: c.host, Source: s.Name, Message: msg, Severity: logtail.DetectSeverity(msg), Clock: now.Unix(), NS: int64(now.Nanosecond())}
		err := enqueue(ctx, c.store, c.host, "log data", id, entry, &line.Boundary, line.End)
		// An existing observation passed the size check before the quota refusal.
		// A newly permitted extended ID must not turn it into a permanent skip.
		if deferred && errors.Is(err, outbox.ErrRecordTooLarge) && !protocol.ValidSampleID(id) {
			entry.SampleID = sampleID()
			err = enqueue(ctx, c.store, c.host, "log data", entry.SampleID, entry, &line.Boundary, line.End)
		}
		if !deferred && (errors.Is(err, outbox.ErrLogQuota) || errors.Is(err, outbox.ErrQueueQuota)) {
			if saveErr := c.store.RememberLogTime(ctx, pos, outbox.Observation{Time: now, Length: length, Digest: line.Digest()}); saveErr != nil {
				return saveErr
			}
		}
		if errors.Is(err, outbox.ErrRecordTooLarge) {
			err := c.store.Advance(ctx, pos, line.Boundary.At(line.End), line.Boundary.Window, "record_too_large")
			if err == nil {
				c.store.OversizedLog()
			}
			return err
		}
		return err
	})
}
