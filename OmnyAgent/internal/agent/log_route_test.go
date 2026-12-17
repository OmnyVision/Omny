//go:build cgo

package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

const logsA = "logs.test:10052"

func routeSchedule(address string) protocol.ActiveChecksResponse {
	return protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true,
		LogsAddress: address, Data: []protocol.ActiveCheckItem{{Key: "agent.ping", Delay: "1"}}}
}

func routeScheduler(t *testing.T, path string, cfg config.Config) (*Scheduler, func()) {
	t.Helper()
	q, closeQ := openQueue(t, path)
	if err := q.Bind(t.Context(), cfg.ServerActive, cfg.Hostname, false); err != nil {
		t.Fatal(err)
	}
	return testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q), closeQ
}

func routeConfig() config.Config {
	cfg := config.Default()
	cfg.Hostname, cfg.ServerActive = "vm", "server.test:10051"
	return cfg
}

func queueLog(t *testing.T, s *Scheduler) protocol.LogEntry {
	t.Helper()
	entry := protocol.LogEntry{
		Host: s.hostname, Source: "app", Message: "hello", SampleID: sampleID(),
		Clock: 1700000000, Severity: "INFO",
	}
	if err := enqueue(t.Context(), s.store, s.hostname, "log data", entry.SampleID, entry, nil, 0); err != nil {
		t.Fatal(err)
	}
	return entry
}

func checkPendingLog(t *testing.T, s *Scheduler, entry protocol.LogEntry) {
	t.Helper()
	rows, err := s.store.Pending(t.Context(), "log data", 4096)
	want, _ := json.Marshal(entry)
	if err != nil || len(rows) != 1 || rows[0].ID != entry.SampleID || !bytes.Equal(rows[0].Payload, want) {
		t.Fatalf("pending logs %v, want %s: %v", rows, want, err)
	}
}

func checkSchedule(t *testing.T, s *Scheduler, resp protocol.ActiveChecksResponse, save bool) {
	t.Helper()
	if err := s.applyChecks(t.Context(), resp, save); err != nil {
		t.Fatal(err)
	}
}

func sendBatch(t *testing.T, s *Scheduler, kind string) {
	t.Helper()
	if err := s.deliver(t.Context(), kind); err != nil {
		t.Fatal(err)
	}
}

func stored(req, reply any) error {
	d := req.(delivery)
	ack := protocol.InfoResponse{Response: "success", BatchID: d.Batch}
	for _, raw := range d.Data {
		var sample struct {
			SampleID string `json:"sample_id"`
		}
		if err := json.Unmarshal(raw, &sample); err != nil {
			return err
		}
		if sample.SampleID == "" {
			return errors.New("missing sample_id")
		}
		ack.Results = append(ack.Results, protocol.SampleResult{SampleID: sample.SampleID, Status: "stored"})
	}
	*reply.(*protocol.InfoResponse) = ack
	return nil
}

func inspectQueue(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestLogRouteMatrix(t *testing.T) {
	client, _ := routeCertificates(t)
	for _, tc := range []struct {
		name, advertised, local string
		samples, logs           bool
		want                    DeliveryStatus
	}{
		{"before schedule", "", "", false, false, DeliveryStatus{"waiting_for_schedule", "waiting_for_schedule", ""}},
		{"no sample ACK", logsA, logsA, false, true, DeliveryStatus{"waiting_for_sample_results", "waiting_for_sample_results", ""}},
		{"no log ACK", "", "", true, false, DeliveryStatus{"ready", "unsupported", ""}},
		{"no log ACK with address", logsA, logsA, true, false, DeliveryStatus{"ready", "unsupported", ""}},
		{"proxy", "", "", true, true, DeliveryStatus{"ready", "proxy", ""}},
		{"proxy with local client", "", logsA, true, true, DeliveryStatus{"ready", "proxy", ""}},
		{"missing local", logsA, "", true, true, DeliveryStatus{"ready", "conflict", "missing_local_address"}},
		{"different port", "logs.test:10053", logsA, true, true, DeliveryStatus{"ready", "conflict", "address_mismatch"}},
		{"different host", "other.test:10052", logsA, true, true, DeliveryStatus{"ready", "conflict", "address_mismatch"}},
		{"whitespace", " ", logsA, true, true, DeliveryStatus{"ready", "conflict", "address_mismatch"}},
		{"invalid address", "logs.test", logsA, true, true, DeliveryStatus{"ready", "conflict", "address_mismatch"}},
		{"missing transport", logsA, logsA, true, true, DeliveryStatus{"ready", "conflict", "direct_transport_unavailable"}},
		{"direct", logsA, logsA, true, true, DeliveryStatus{"ready", "direct", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := routeConfig()
			cfg.Logs.Address, cfg.Logs.TLS = tc.local, client
			path := filepath.Join(t.TempDir(), "agent.db")
			s, closeQ := routeScheduler(t, path, cfg)
			defer closeQ()
			db := inspectQueue(t, path)
			entry := queueLog(t, s)
			checkPendingLog(t, s, entry)
			// A due retry must keep its original counter and deadline when blocked.
			if _, err := db.Exec("INSERT INTO attempts VALUES(?,2,17)", entry.SampleID); err != nil {
				t.Fatal(err)
			}
			logs := map[string]int{}
			pings := 0
			capture := func(channel string) func(any, any) error {
				return func(req, reply any) error {
					d := req.(delivery)
					if d.Host != cfg.Hostname || len(d.Data) != 1 {
						t.Fatalf("unexpected batch %+v", d)
					}
					switch d.Request {
					case "log data":
						want, _ := json.Marshal(entry)
						if !bytes.Equal(want, d.Data[0]) {
							t.Fatal("wrong log", string(d.Data[0]))
						}
						logs[channel]++
					case "agent data":
						var ping protocol.AgentData
						if err := json.Unmarshal(d.Data[0], &ping); err != nil || channel != "active" || ping.Key != "agent.ping" || ping.Value != "1" {
							t.Fatal(channel, ping, err)
						}
						pings++
					default:
						t.Fatal(d.Request)
					}
					return stored(req, reply)
				}
			}
			s.exchange = capture("active")
			if tc.name == "missing transport" {
				s.exchangeLogs = nil
			} else if s.exchangeLogs != nil {
				s.exchangeLogs = capture("direct")
			}
			if tc.name != "before schedule" {
				resp := routeSchedule(tc.advertised)
				resp.SupportsSampleResults, resp.SupportsLogResults = tc.samples, tc.logs
				checkSchedule(t, s, resp, false)
			}
			if got := s.DeliveryStatus(); got != tc.want {
				t.Fatalf("status %+v want %+v", got, tc.want)
			}
			for range 3 {
				sendBatch(t, s, "log data")
			}
			s.collect(t.Context())
			sendBatch(t, s, "agent data")
			st, err := s.store.Status(t.Context())
			if err != nil || st.Lost != 0 || (tc.samples && (pings != 1 || st.MetricBytes != 0)) || (!tc.samples && pings != 0) {
				t.Fatal(pings, st, err)
			}
			var n, due int64
			err = db.QueryRow("SELECT n,due FROM attempts WHERE id=?", entry.SampleID).Scan(&n, &due)
			switch tc.want.LogRoute {
			case "direct", "proxy":
				channel := "active"
				if tc.want.LogRoute == "direct" {
					channel = "direct"
				}
				if len(logs) != 1 || logs[channel] != 1 || st.LogBytes != 0 || st.Logs != 0 || !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(logs, st, err)
				}
			default:
				raw, _ := json.Marshal(entry)
				if len(logs) != 0 || st.LogBytes != int64(len(raw)) || st.Logs != 1 || err != nil || n != 2 || due != 17 {
					t.Fatal(logs, st, n, due, err)
				}
				checkPendingLog(t, s, entry)
			}
		})
	}
}

func TestLogRouteRestore(t *testing.T) {
	client, _ := routeCertificates(t)
	for _, tc := range []struct{ name, local, last, want string }{
		{"empty local", "", logsA, "conflict"}, {"changed local", "other.test:10052", logsA, "conflict"},
		{"same local", logsA, logsA, "direct"}, {"saved conflict replaces direct", logsA, "other.test:10052", "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := routeConfig()
			cfg.Logs.Address, cfg.Logs.TLS = logsA, client
			path := filepath.Join(t.TempDir(), "agent.db")
			s, closeQ := routeScheduler(t, path, cfg)
			entry := queueLog(t, s)
			checkSchedule(t, s, routeSchedule(logsA), true)
			checkSchedule(t, s, routeSchedule(tc.last), true)
			closeQ()
			cfg.Logs.Address = tc.local
			s, closeQ = routeScheduler(t, path, cfg)
			defer closeQ()
			metrics, logs := 0, 0
			s.exchange = func(req, reply any) error {
				d := req.(delivery)
				if d.Request != "agent data" {
					t.Fatal(d.Request)
				}
				metrics++
				return stored(req, reply)
			}
			if s.exchangeLogs != nil {
				s.exchangeLogs = func(req, reply any) error {
					want, _ := json.Marshal(entry)
					d := req.(delivery)
					if d.Request != "log data" || len(d.Data) != 1 || !bytes.Equal(d.Data[0], want) {
						t.Fatal(d)
					}
					logs++
					return stored(req, reply)
				}
			}
			if err := s.restore(t.Context()); err != nil {
				t.Fatal(err)
			}
			if s.DeliveryStatus().LogRoute != tc.want {
				t.Fatal(s.DeliveryStatus())
			}
			s.collect(t.Context())
			sendBatch(t, s, "agent data")
			sendBatch(t, s, "log data")
			if metrics != 1 {
				t.Fatal(metrics)
			}
			if tc.want == "conflict" {
				if logs != 0 {
					t.Fatal(logs)
				}
				checkPendingLog(t, s, entry)
				if tc.local == "" {
					return
				}
				checkSchedule(t, s, routeSchedule(tc.local), true)
				sendBatch(t, s, "log data")
			}
			if logs != 1 {
				t.Fatal(logs)
			}
		})
	}
}

func TestLogRouteConcurrentRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg := routeConfig()
	cfg.Logs.Address = logsA
	cfg.Logs.TLS, _ = routeCertificates(t)
	path := filepath.Join(t.TempDir(), "agent.db")
	s, closeQ := routeScheduler(t, path, cfg)
	defer closeQ()
	db := inspectQueue(t, path)
	first := queueLog(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	var direct, proxy, pings atomic.Int32
	var retryID string
	lostACK := errors.New("lost ACK")
	s.exchangeLogs = func(req, reply any) error {
		d := req.(delivery)
		if retryID != "" {
			var entry protocol.LogEntry
			if d.Request != "log data" || len(d.Data) != 1 || json.Unmarshal(d.Data[0], &entry) != nil || entry.SampleID != retryID {
				return fmt.Errorf("wrong retry batch %+v", d)
			}
			return lostACK
		}
		want, _ := json.Marshal(first)
		if d.Request != "log data" || len(d.Data) != 1 || !bytes.Equal(want, d.Data[0]) || direct.Add(1) != 1 {
			return fmt.Errorf("unexpected direct batch %+v", d)
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return stored(req, reply)
	}
	var proxyID string
	s.exchange = func(req, reply any) error {
		d := req.(delivery)
		switch d.Request {
		case "agent data":
			pings.Add(1)
		case "log data":
			var entry protocol.LogEntry
			if len(d.Data) != 1 || json.Unmarshal(d.Data[0], &entry) != nil || entry.SampleID != proxyID || proxyID == "" {
				return fmt.Errorf("unexpected proxy batch %+v", d)
			}
			proxy.Add(1)
		default:
			return fmt.Errorf("unexpected request %s", d.Request)
		}
		return stored(req, reply)
	}
	initial := routeSchedule(logsA)
	initial.Data = nil
	checkSchedule(t, s, initial, true)
	done := make(chan error, 1)
	go func() { done <- s.deliver(ctx, "log data") }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("no direct request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	conflict := routeSchedule("other.test:10052")
	checkSchedule(t, s, conflict, true)
	if state := s.DeliveryStatus(); state != (DeliveryStatus{"ready", "conflict", "address_mismatch"}) {
		t.Fatal(state)
	}
	s.collect(ctx)
	sendBatch(t, s, "agent data")
	close(release)
	if err := <-done; err != nil || pings.Load() != 1 {
		t.Fatal(pings.Load(), err)
	}
	second := queueLog(t, s)
	sendBatch(t, s, "log data")
	checkPendingLog(t, s, second)
	var attempts int
	if err := db.QueryRow("SELECT count(*) FROM attempts").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal(attempts, err)
	}
	proxyID = second.SampleID
	checkSchedule(t, s, routeSchedule(""), false)
	sendBatch(t, s, "log data")
	checkSchedule(t, s, conflict, false)
	third := queueLog(t, s)
	sendBatch(t, s, "log data")
	checkPendingLog(t, s, third)
	if direct.Load() != 1 || proxy.Load() != 1 {
		t.Fatal(direct.Load(), proxy.Load())
	}

	// Alternate two schedules which both prohibit sending logs to ServerActive.
	// Retain the row for each valid direct attempt by returning a lost ACK.
	retryID = third.SampleID
	checkSchedule(t, s, initial, false)
	stopUpdates := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stopUpdates:
				return
			default:
			}
			if err := s.applyChecks(ctx, initial, false); err != nil {
				t.Error(err)
				return
			}
			if err := s.applyChecks(ctx, conflict, false); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for range 100 {
		state := s.DeliveryStatus()
		if state.LogRoute != "direct" && state.LogRoute != "conflict" {
			t.Error(state)
		}
		if err := s.deliver(ctx, "log data"); err != nil && !errors.Is(err, lostACK) {
			t.Error(err)
		}
		if _, err := db.Exec("UPDATE attempts SET due=0 WHERE id=?", third.SampleID); err != nil {
			t.Error(err)
		}
	}
	close(stopUpdates)
	wg.Wait()
	checkPendingLog(t, s, third)
	if proxy.Load() != 1 {
		t.Fatal(proxy.Load())
	}
}

func TestLogRouteAckAndRetry(t *testing.T) {
	cfg := routeConfig()
	cfg.Logs.Address = logsA
	cfg.Logs.TLS, _ = routeCertificates(t)
	path := filepath.Join(t.TempDir(), "agent.db")
	s, closeQ := routeScheduler(t, path, cfg)
	defer closeQ()
	db := inspectQueue(t, path)
	checkSchedule(t, s, routeSchedule(logsA), false)
	entry := queueLog(t, s)
	rows, err := s.store.Pending(t.Context(), "log data", 4096)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var finalAck protocol.InfoResponse
	s.exchange = func(any, any) error { t.Fatal("log reached ServerActive"); return nil }
	for _, mode := range []string{"lost ACK", "retry", "empty status", "omitted", "foreign batch", "foreign ID", "duplicate ID", "stored"} {
		s.exchangeLogs = func(req, reply any) error {
			d := req.(delivery)
			want, _ := json.Marshal(entry)
			if len(d.Data) != 1 || !bytes.Equal(d.Data[0], want) {
				t.Fatal(mode, d)
			}
			if err := stored(req, reply); err != nil {
				return err
			}
			ack := reply.(*protocol.InfoResponse)
			switch mode {
			case "stored":
				finalAck = *ack
			case "lost ACK":
				return errors.New(mode)
			case "retry":
				ack.Results[0].Status = "retry"
			case "empty status":
				ack.Results[0].Status = ""
			case "omitted":
				ack.Results = nil
			case "foreign batch":
				ack.BatchID = "other"
			case "foreign ID":
				ack.Results = append(ack.Results, protocol.SampleResult{SampleID: "foreign", Status: "stored"})
			case "duplicate ID":
				ack.Results = append(ack.Results, ack.Results[0])
			}
			return nil
		}
		err := s.deliver(t.Context(), "log data")
		wantErr := mode == "lost ACK" || mode == "foreign batch" || mode == "foreign ID" || mode == "duplicate ID"
		if (err != nil) != wantErr {
			t.Fatal(mode, err)
		}
		if mode == "stored" {
			break
		}
		var n int
		var due int64
		if err := db.QueryRow("SELECT n,due FROM attempts WHERE id=?", entry.SampleID).Scan(&n, &due); err != nil || n < 1 || due <= 0 {
			t.Fatal(mode, n, due, err)
		}
		if _, err := db.Exec("UPDATE attempts SET due=0 WHERE id=?", entry.SampleID); err != nil {
			t.Fatal(err)
		}
		checkPendingLog(t, s, entry)
	}
	sendBatch(t, s, "log data")
	rejected := queueLog(t, s)
	if err := s.store.Apply(t.Context(), finalAck.BatchID, rows, finalAck); err == nil {
		t.Fatal("applied stale ACK twice")
	}
	checkPendingLog(t, s, rejected)
	s.exchangeLogs = func(req, reply any) error {
		if err := stored(req, reply); err != nil {
			return err
		}
		r := &reply.(*protocol.InfoResponse).Results[0]
		if r.SampleID != rejected.SampleID {
			t.Fatal(r)
		}
		r.Status, r.Reason = "rejected", "invalid_source"
		return nil
	}
	sendBatch(t, s, "log data")
	st, err := s.store.Status(t.Context())
	if err != nil || st.Bytes != 0 || st.Logs != 0 || st.Rejected["invalid_source"] != 1 {
		t.Fatal(st, err)
	}
	var attempts int
	if err := db.QueryRow("SELECT count(*) FROM attempts").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal(attempts, err)
	}
}

func TestLogRouteRun(t *testing.T) {
	cfg := routeConfig()
	cfg.Logs.Address = logsA
	cfg.Logs.TLS, _ = routeCertificates(t)
	s, closeQ := routeScheduler(t, filepath.Join(t.TempDir(), "agent.db"), cfg)
	defer closeQ()
	entry := queueLog(t, s)
	s.refreshInterval = 25 * time.Millisecond
	var recovered atomic.Bool
	var logs, pings atomic.Int32
	s.exchange = func(req, reply any) error {
		switch d := req.(type) {
		case protocol.ActiveChecksRequest:
			addr := "other.test:10052"
			if recovered.Load() {
				addr = logsA
			}
			*reply.(*protocol.ActiveChecksResponse) = routeSchedule(addr)
		case delivery:
			if d.Request != "agent data" {
				t.Errorf("unexpected %s on ServerActive", d.Request)
				return errors.New("wrong channel")
			}
			pings.Add(1)
			return stored(d, reply)
		default:
			return fmt.Errorf("unexpected %T", req)
		}
		return nil
	}
	s.exchangeLogs = func(req, reply any) error {
		want, _ := json.Marshal(entry)
		d := req.(delivery)
		if !recovered.Load() || len(d.Data) != 1 || !bytes.Equal(d.Data[0], want) {
			t.Errorf("unexpected direct request %+v", d)
		}
		logs.Add(1)
		return stored(req, reply)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
			st, err := s.store.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !recovered.Load() && pings.Load() >= 2 && st.LastSuccess != 0 {
				if st.Logs != 1 || logs.Load() != 0 || s.DeliveryStatus().LogRoute != "conflict" {
					t.Fatal(st, logs.Load(), s.DeliveryStatus())
				}
				recovered.Store(true)
			}
			if recovered.Load() && st.Logs == 0 {
				if logs.Load() != 1 || st.Lost != 0 {
					t.Fatal(logs.Load(), st)
				}
				return
			}
		}
	}
}

// A bad schedule or a failed SQLite save cannot supersede the accepted state.
func TestLogRouteFailedUpdate(t *testing.T) {
	cfg := routeConfig()
	s, closeQ := routeScheduler(t, filepath.Join(t.TempDir(), "agent.db"), cfg)
	defer closeQ()
	checkSchedule(t, s, routeSchedule(logsA), true)
	s.collect(t.Context())
	prev := s.checks[0]
	bad := routeSchedule("")
	bad.Data[0].Delay = "invalid"
	if err := s.applyChecks(t.Context(), bad, true); err == nil {
		t.Fatal("invalid schedule accepted")
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.applyChecks(t.Context(), routeSchedule(""), true); !errors.Is(err, sql.ErrConnDone) {
		t.Fatal("failed save accepted")
	}
	if s.DeliveryStatus().LogRoute != "conflict" || len(s.checks) != 1 || s.checks[0].lastSent != prev.lastSent {
		t.Fatal(s.DeliveryStatus(), s.checks)
	}
	checkSchedule(t, s, routeSchedule(""), false)
	if s.DeliveryStatus().LogRouteReason != "" || s.checks[0].lastSent != prev.lastSent {
		t.Fatal(s.DeliveryStatus(), s.checks)
	}
}

func TestLogRouteRecovery(t *testing.T) {
	cfg := routeConfig()
	cfg.Logs.Address = logsA
	cfg.Logs.TLS, _ = routeCertificates(t)
	path := filepath.Join(t.TempDir(), "agent.db")
	s, closeQ := routeScheduler(t, path, cfg)
	defer closeQ()
	db := inspectQueue(t, path)
	entry := queueLog(t, s)
	checkPendingLog(t, s, entry)
	offline := errors.New("connection failed")
	calls := 0
	s.exchangeLogs = func(req, reply any) error {
		d := req.(delivery)
		want, _ := json.Marshal(entry)
		if d.Request != "log data" || len(d.Data) != 1 || !bytes.Equal(d.Data[0], want) {
			t.Fatal(d)
		}
		calls++
		if calls == 1 {
			return offline
		}
		return stored(req, reply)
	}
	s.exchange = func(any, any) error { t.Fatal("log reached ServerActive"); return nil }
	checkSchedule(t, s, routeSchedule(logsA), true)
	if err := s.deliver(t.Context(), "log data"); !errors.Is(err, offline) {
		t.Fatal(err)
	}
	attempt := func() (n, due int64) {
		t.Helper()
		if err := db.QueryRow("SELECT n,due FROM attempts WHERE id=?", entry.SampleID).Scan(&n, &due); err != nil {
			t.Fatal(err)
		}
		return
	}
	n, due := attempt()
	checkSchedule(t, s, routeSchedule("other.test:10052"), true)
	sendBatch(t, s, "log data")
	if count, deadline := attempt(); n != 1 || count != n || deadline != due || calls != 1 {
		t.Fatal(count, deadline, n, due, calls)
	}
	// Simulate expiry of the real retry delay while the conflict is still active.
	if _, err := db.Exec("UPDATE attempts SET due=0 WHERE id=?", entry.SampleID); err != nil {
		t.Fatal(err)
	}
	sendBatch(t, s, "log data")
	checkPendingLog(t, s, entry)
	checkSchedule(t, s, routeSchedule(logsA), true)
	sendBatch(t, s, "log data")
	st, err := s.store.Status(t.Context())
	if err != nil || st.Logs != 0 || st.LogBytes != 0 || calls != 2 {
		t.Fatal(calls, st, err)
	}
}

func TestBlockedNamespaceDoesNotStarveUUID(t *testing.T) {
	for _, count := range []int{1, 256} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("count=%d/restart=%t", count, restart), func(t *testing.T) {
				cfg := routeConfig()
				cfg.Logs.Address = logsA
				cfg.Logs.TLS, _ = routeCertificates(t)
				cfg.Logs.Autonomous = true
				path := filepath.Join(t.TempDir(), "agent.db")
				s, closeQ := routeScheduler(t, path, cfg)
				defer func() { closeQ() }()
				checkSchedule(t, s, routeSchedule(logsA), false)
				permit := protocol.LogPermit{Namespace: protocol.LogNamespace{Installation: fmt.Sprintf("%032x", 1), Generation: fmt.Sprintf("%032x", 2)}, Until: time.Now().Add(time.Minute).UnixMilli()}
				s.permit = permit
				expected := map[string]bool{}
				for range count {
					id := s.logID()
					expected[id] = true
					if err := enqueue(t.Context(), s.store, s.hostname, "log data", id, protocol.LogEntry{SampleID: id, Message: "pending"}, nil, 0); err != nil {
						t.Fatal(err)
					}
				}
				if restart {
					closeQ()
					cfg.Logs.Autonomous = false
					s, closeQ = routeScheduler(t, path, cfg)
				}
				checkSchedule(t, s, routeSchedule(""), false)
				ordinary := queueLog(t, s)
				var previous protocol.InfoResponse
				s.exchange = func(req, reply any) error {
					if err := stored(req, reply); err != nil {
						return err
					}
					previous = *reply.(*protocol.InfoResponse)
					if len(previous.Results) != 1 || previous.Results[0].SampleID != ordinary.SampleID {
						t.Fatal("proxy got extended ID")
					}
					checkSchedule(t, s, routeSchedule(logsA), false)
					return nil
				}
				sendBatch(t, s, "log data")
				rows, err := s.store.Pending(t.Context(), "log data", 1<<20)
				if err != nil || len(rows) != count {
					t.Fatal(len(rows), err)
				}
				if s.store.Apply(t.Context(), previous.BatchID, rows, previous) == nil {
					t.Fatal("accepted foreign ACK")
				}
				s.exchangeLogs = func(req, reply any) error {
					if p, ok := reply.(*protocol.LogPermit); ok {
						*p = permit
						return nil
					}
					if err := stored(req, reply); err != nil {
						return err
					}
					for _, r := range reply.(*protocol.InfoResponse).Results {
						if !expected[r.SampleID] {
							t.Fatal("unexpected replay", r.SampleID)
						}
						delete(expected, r.SampleID)
					}
					return nil
				}
				s.permit = permit
				s.permit.Namespace.Generation = fmt.Sprintf("%032x", 3)
				sendBatch(t, s, "log data")
				if len(expected) != count {
					t.Fatal("foreign namespace")
				}
				s.renewForDelivery(t.Context())
				if restart && !protocol.ValidSampleID(s.logID()) {
					t.Fatal("issued ID with issuance disabled")
				}
				sendBatch(t, s, "log data")
				sendBatch(t, s, "log data")
				if pending, err := s.store.HasExtendedLogs(t.Context()); err != nil || pending || len(expected) != 0 {
					t.Fatal(pending, err, len(expected))
				}
			})
		}
	}
}
