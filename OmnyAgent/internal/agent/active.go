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

	refreshInterval time.Duration
	store           *outbox.Store

	applyMu sync.Mutex // Keep persisted and published schedules in the same order.
	mu      sync.Mutex
	state   DeliveryStatus
	checks  []checkEntry

	directAddress string
	exchangeLogs  func(any, any) error
	exchange      func(any, any) error
}

type checkEntry struct {
	interval time.Duration
	item     protocol.ActiveCheckItem
	lastSent time.Time
}

func NewScheduler(reg *plugin.Registry, cfg config.Config, log zerolog.Logger, store *outbox.Store) (*Scheduler, error) {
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
	if s.autonomous && s.exchangeLogs != nil {
		loop(5*time.Second, s.refreshPermit)
	}
	loop(s.refreshInterval, func() { s.refresh(ctx) })
	loop(time.Second, func() { s.collect(ctx) })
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
	for _, previous := range s.checks {
		if i, ok := index[previous.item.Key]; ok {
			next[i].lastSent = previous.lastSent
		}
	}
	s.checks = next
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

func (s *Scheduler) collect(ctx context.Context) {
	now := time.Now()

	// Собираем ключи, которые пора отправить, под короткой блокировкой.
	s.mu.Lock()
	var dueKeys []string
	for i := range s.checks {
		e := &s.checks[i]
		if now.Sub(e.lastSent) < e.interval {
			continue
		}
		dueKeys = append(dueKeys, e.item.Key)
		e.lastSent = now
	}
	s.mu.Unlock()

	if len(dueKeys) == 0 {
		return
	}

	// Выполняем плагины вне блокировки, чтобы медленная проверка не блокировала refresh.

	for _, key := range dueKeys {
		value, err := s.registry.Execute(ctx, key)
		if err != nil {
			s.store.MetricLost()
			s.log.Debug().Err(err).Str("key", key).Msg("active check failed")
			continue
		}
		now := time.Now()
		id := sampleID()
		d := protocol.AgentData{Host: s.hostname, Key: key, Value: value, Clock: now.Unix(), NS: int64(now.Nanosecond()), SampleID: id}
		if err := enqueue(ctx, s.store, s.hostname, "agent data", id, d, nil, 0); err != nil {
			s.store.MetricLost()
			s.log.Error().Err(err).Str("key", key).Msg("active measurement lost")
		}
	}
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
func enqueue(ctx context.Context, store *outbox.Store, host, kind, id string, value any, pos *outbox.Position, end int64) error {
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
	if s.transport(kind) == nil {
		return nil
	}
	d, budget := envelope(s.hostname, kind, sampleID())
	rows, err := s.store.Pending(ctx, kind, budget)
	if err != nil || len(rows) == 0 {
		return err
	}
	// Admission after Pending pins this batch to its transport across refreshes.
	exchange := s.transport(kind)
	if kind == "log data" {
		for _, row := range rows {
			if ns, ok := protocol.ParseLogID(row.ID); ok && ns.Installation != "" {
				s.mu.Lock()
				direct := s.state.LogRoute == routeDirect && s.permit.Namespace == ns && permitValid(s.permit, time.Now())
				s.mu.Unlock()
				if !direct {
					return nil
				}
				exchange = s.exchangeLogs
			}
		}
	}
	if exchange == nil {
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
