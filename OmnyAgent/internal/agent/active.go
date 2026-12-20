package agent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/pkg/protocol"

	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
)

// Scheduler реализует активный режим: периодически запрашивает у сервера
// список активных проверок и отправляет собранные значения.
type Scheduler struct {
	autonomous   bool
	permit       protocol.LogPermit
	serverActive string
	hostname     string
	hostMetadata string
	registry     *plugin.Registry
	log          zerolog.Logger

	checkTimeout    time.Duration
	refreshInterval time.Duration
	store           *outbox.Store

	applyMu  sync.Mutex // Keep persisted and published schedules in the same order.
	mu       sync.Mutex
	state    DeliveryStatus
	checks   []checkEntry
	index    map[string]int
	revision uint64
	busy     map[string]<-chan struct{}

	directAddress string
	exchangeLogs  func(any, any) error
	exchange      func(any, any) error
}

type checkEntry struct {
	interval      time.Duration
	item          protocol.ActiveCheckItem
	lastSent      time.Time
	unsupportedAt time.Time
	dueSince      time.Time
	revision      uint64
}

func NewScheduler(reg *plugin.Registry, cfg config.Config, log zerolog.Logger, store *outbox.Store) (*Scheduler, error) {
	seconds := int64(cfg.Timeout)
	if seconds <= 0 {
		seconds = 3
	}
	if seconds > int64((1<<63-1)/time.Second) {
		return nil, errors.New("active Timeout overflows time.Duration (maximum 9223372036 seconds)")
	}
	tlsCfg, err := clientTLSConfig(cfg)
	if err != nil {
		return nil, err
	}
	var direct func(any, any) error
	if addr := cfg.Logs.Address; addr != "" {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || port == "" {
			return nil, fmt.Errorf("invalid Logs.Address %q", addr)
		}
		t := cfg.Logs.TLS
		if t.Mode != "cert" || t.CAFile == "" || t.InsecureSkipVerify {
			return nil, errors.New("Logs.TLS requires verified mutual TLS")
		}
		transport, err := t.ClientTLSConfig()
		if err != nil {
			return nil, err
		}
		if transport.ServerName == "" {
			transport.ServerName = host
		}
		direct = func(req, out any) error { return roundTrip(addr, 3*time.Second, transport, cfg.ActiveFormat, req, out) }
	}
	return &Scheduler{autonomous: cfg.Logs.Autonomous, directAddress: cfg.Logs.Address, exchangeLogs: direct,
		serverActive: cfg.ServerActive,
		hostname:     cfg.Hostname,
		hostMetadata: cfg.HostMetadata,
		registry:     reg,
		log:          log,

		state:           DeliveryStatus{Delivery: waitingForSchedule, LogRoute: waitingForSchedule},
		checkTimeout:    time.Duration(seconds) * time.Second,
		busy:            make(map[string]<-chan struct{}),
		refreshInterval: 120 * time.Second,
		store:           store,
		exchange: func(req, out any) error {
			return roundTrip(cfg.ServerActive, 3*time.Second, tlsCfg, cfg.ActiveFormat, req, out)
		},
	}, nil
}

// Run запускает активный цикл до отмены ctx.
func (s *Scheduler) Run(ctx context.Context) {
	if err := s.restore(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.log.Error().Err(err).Msg("restore active schedule")
	}
	var workers sync.WaitGroup
	loop := func(interval time.Duration, fn func()) {
		workers.Go(func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for ctx.Err() == nil {
				fn()
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	if s.exchangeLogs != nil {
		loop(5*time.Second, func() { s.renewForDelivery(ctx) })
	}
	loop(s.refreshInterval, func() { s.refresh(ctx) })
	workers.Go(func() {
		ticker := time.NewTicker(collectionTick)
		defer ticker.Stop()
		s.dispatch(ctx, ticker.C)
	})
	for _, kind := range []string{"agent data", "log data"} {
		loop(time.Second, func() {
			if err := s.deliver(ctx, kind); err != nil {
				s.log.Warn().Err(err).Str("kind", kind).Msg("delivery failed")
			}
		})
	}
	workers.Wait()
}

func (s *Scheduler) restore(ctx context.Context) error {
	b, err := s.store.Saved(ctx, s.snapshotKey())
	if err != nil {
		return err
	}
	var resp protocol.ActiveChecksResponse
	if err = json.Unmarshal(b, &resp); err != nil {
		return err
	}
	return s.applyChecks(ctx, resp, false)
}
func (s *Scheduler) snapshotKey() string { return "schedule/" + s.serverActive + "/" + s.hostname }
func (s *Scheduler) refresh(ctx context.Context) {
	var resp protocol.ActiveChecksResponse
	err := s.exchange(protocol.ActiveChecksRequest{Request: "active checks", Host: s.hostname, HostMetadata: s.hostMetadata}, &resp)
	if err == nil && resp.Response != "success" {
		err = errors.New("server declined active checks")
	}
	if err == nil {
		err = s.applyChecks(ctx, resp, true)
	}
	if err != nil {
		s.log.Warn().Err(err).Msg("refresh schedule")
	}
}
func (s *Scheduler) applyChecks(ctx context.Context, resp protocol.ActiveChecksResponse, save bool) error {
	checks := resp.Data
	if len(checks) > 10_000 {
		return fmt.Errorf("active schedule contains %d checks", len(checks))
	}
	next := make([]checkEntry, len(checks))
	index := make(map[string]int, len(checks))
	for i, item := range checks {
		if item.Key == "" {
			return fmt.Errorf("empty key at index %d", i)
		}
		if _, duplicate := index[item.Key]; duplicate {
			return fmt.Errorf("duplicate active key %q", item.Key)
		}
		delay := item.Delay
		if _, err := strconv.ParseUint(delay, 10, 64); err == nil {
			delay += "s"
		}
		interval, err := time.ParseDuration(delay)
		if err != nil {
			return fmt.Errorf("invalid delay for %q: %w", item.Key, err)
		}
		if interval <= 0 {
			return fmt.Errorf("invalid delay for %q", item.Key)
		}
		next[i].interval = interval
		index[item.Key] = i
		next[i].item = item
	}
	state := logRoute(resp, s.directAddress, s.exchangeLogs != nil)
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if save {
		b, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		if err = s.store.Save(ctx, s.snapshotKey(), b); err != nil {
			return err
		}
	}
	s.mu.Lock()
	previousState := s.state
	s.revision++
	for i := range next {
		next[i].revision = s.revision
	}
	for _, previous := range s.checks {
		i, ok := index[previous.item.Key]
		if !ok || next[i].item.ItemID != previous.item.ItemID {
			// A new assignment starts fresh. The busy key still fences the old call.
			continue
		}
		next[i].lastSent = previous.lastSent
		next[i].unsupportedAt = previous.unsupportedAt
		next[i].revision = previous.revision
		if next[i].interval == previous.interval {
			next[i].dueSince = previous.dueSince
		}
	}
	s.checks, s.index = next, index
	s.state = state
	if state.LogRoute != routeDirect {
		s.permit = protocol.LogPermit{}
	}
	s.mu.Unlock()
	if state != previousState && state.LogRoute == routeConflict {
		s.log.Warn().Str("log_route_reason", state.LogRouteReason).Msg("log delivery blocked by active schedule")
	}
	return nil
}

func sampleID() string {
	var b [16]byte
	// crypto/rand.Read fills the entire buffer or terminates the process (Go 1.26).
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type delivery struct {
	Request string            `json:"request"`
	Host    string            `json:"host"`
	Batch   string            `json:"batch_id"`
	Data    []json.RawMessage `json:"data"`
}

func envelope(host, kind, id string) (delivery, int) {
	d := delivery{kind, host, id, []json.RawMessage{}}
	b, _ := json.Marshal(d)
	return d, (1 << 20) - len(b) - 1
}
func enqueue(ctx context.Context, store *outbox.Store, host, kind, id string, value any, pos *outbox.LogBoundary, end int64) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, budget := envelope(host, kind, id)
	if len(b) > budget {
		if kind == "agent data" {
			return store.Reject(ctx, kind, id, b, "record_too_large")
		}
		return outbox.ErrRecordTooLarge
	}
	return store.Append(ctx, kind, id, b, pos, end)
}
func (s *Scheduler) deliver(ctx context.Context, kind string) error {
	transport, allowed := s.transport(kind)
	if transport == nil {
		return nil
	}
	d, budget := envelope(s.hostname, kind, sampleID())
	var rows []outbox.Record
	var err error
	if kind == "log data" {
		rows, err = s.store.PendingLogs(ctx, budget, allowed)
	} else {
		rows, err = s.store.Pending(ctx, kind, budget)
	}
	if err != nil || len(rows) == 0 {
		return err
	}
	// Recheck admission after SQLite I/O and pin the selected transport through Apply.
	exchange, current := s.transport(kind)
	if exchange == nil || allowed != "" && current != allowed {
		return nil
	}
	if err = s.store.Attempt(ctx, rows); err != nil {
		return err
	}
	for _, r := range rows {
		d.Data = append(d.Data, r.Payload)
	}
	var ack protocol.InfoResponse
	if err = exchange(d, &ack); err != nil {
		return err
	}
	return s.store.Apply(ctx, d.Batch, rows, ack)
}
