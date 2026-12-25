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
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mattn/go-sqlite3"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

func deliveryScheduler(t *testing.T, path string) *Scheduler {
	t.Helper()
	s, closeQueue := routeScheduler(t, path, routeConfig())
	t.Cleanup(closeQueue)
	checkSchedule(t, s, routeSchedule(""), false)
	return s
}

func queueSamples(t *testing.T, s *Scheduler, kind string, n int) {
	t.Helper()
	for range n {
		id := sampleID()
		if err := enqueue(t.Context(), s.store, s.hostname, kind, id, map[string]string{"sample_id": id}, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIS10BoundedDrain(t *testing.T) {
	for _, n := range []int{0, 1, 255, 256, 257, 513, 3072} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := deliveryScheduler(t, ":memory:")
			queueSamples(t, s, "agent data", n)
			batches := map[string]bool{}
			sent := 0
			s.exchange = func(req, out any) error {
				d := req.(delivery)
				if batches[d.Batch] || d.Batch == "" || len(d.Data) != min(256, n-sent) {
					t.Fatal(d.Batch, len(d.Data))
				}
				batches[d.Batch] = true
				sent += len(d.Data)
				return stored(d, out)
			}
			for _, limit := range []int{4, 8} {
				start := time.Now()
				exhausted, err := s.drain(t.Context(), "agent data", limit, start.Add(time.Minute))
				if err != nil || exhausted != (n == 3072) {
					t.Fatal("budget", limit, exhausted, err)
				}
				t.Logf("budget=%d sent=%d elapsed=%v", limit, sent, time.Since(start))
				if limit == 4 && sent != min(n, 1024) {
					t.Fatal(sent)
				}
			}
			if sent != n || len(batches) != (n+255)/256 {
				t.Fatal(sent, len(batches))
			}
		})
	}
}

func TestIS10DeliveryCadence(t *testing.T) {
	for _, tc := range []struct {
		name, status            string
		duration, second, third time.Duration
	}{
		{"fast", "stored", 490 * time.Millisecond, 490 * time.Millisecond, time.Second},
		{"boundary", "stored", 500 * time.Millisecond, time.Second, 2 * time.Second},
		{"slow", "stored", 550 * time.Millisecond, time.Second, 2 * time.Second},
		{"overrun", "stored", 1200 * time.Millisecond, 1210 * time.Millisecond, 2420 * time.Millisecond},
		{"slow failure", "error", 1200 * time.Millisecond, 2200 * time.Millisecond, 4400 * time.Millisecond},
		{"empty ACK", "empty", 550 * time.Millisecond, 1550 * time.Millisecond, 3100 * time.Millisecond},
		{"retry only", "retry", 550 * time.Millisecond, 1550 * time.Millisecond, 3100 * time.Millisecond},
		{"bad ACK", "invalid", 550 * time.Millisecond, 1550 * time.Millisecond, 3100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := deliveryScheduler(t, ":memory:")
				queueSamples(t, s, "agent data", 3*256)
				var starts []time.Duration
				start := time.Now()
				s.exchange = func(req, out any) error {
					d := req.(delivery)
					starts = append(starts, time.Since(start))
					if len(d.Data) != 256 {
						t.Errorf("incomplete batch: %d", len(d.Data))
					}
					time.Sleep(tc.duration)
					if tc.status == "error" {
						return errors.New("offline")
					}
					if err := stored(req, out); err != nil {
						return err
					}
					ack := out.(*protocol.InfoResponse)
					switch tc.status {
					case "empty":
						ack.Results = nil
					case "retry":
						for i := range ack.Results {
							ack.Results[i].Status = "retry"
						}
					case "invalid":
						ack.BatchID = "wrong"
					}
					return nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				go func() { defer close(done); s.runDelivery(ctx, "agent data") }()
				time.Sleep(tc.third + tc.duration + time.Millisecond)
				synctest.Wait()
				stopped := time.Now()
				cancel()
				<-done
				if !time.Now().Equal(stopped) {
					t.Fatal("cancellation waited for timer")
				}
				if want := []time.Duration{0, tc.second, tc.third}; !slices.Equal(starts, want) {
					t.Fatalf("starts %v, want %v", starts, want)
				}
				st, err := s.store.Status(t.Context())
				if err != nil || (st.Bytes == 0) != (tc.status == "stored") {
					t.Fatal(st, err)
				}
			})
		})
	}
}

func TestIS10BackoffOnNoProgress(t *testing.T) {
	for _, mode := range []string{"offline", "empty", "retry", "", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			s := deliveryScheduler(t, ":memory:")
			queueSamples(t, s, "log data", 257)
			calls := 0
			if mode == "conflict" {
				checkSchedule(t, s, routeSchedule(logsA), false)
			}
			s.exchange = func(req, out any) error {
				calls++
				if mode == "offline" {
					return errors.New("offline")
				}
				if err := stored(req, out); err != nil {
					return err
				}
				a := out.(*protocol.InfoResponse)
				if mode == "empty" {
					a.Results = nil
				}
				for i := range a.Results {
					a.Results[i].Status = mode
				}
				return nil
			}
			exhausted, err := s.drain(t.Context(), "log data", 8, time.Now().Add(time.Minute))
			if exhausted || (err != nil) != (mode == "offline") {
				t.Fatal(err)
			}
			st, err := s.store.Status(t.Context())
			want, remaining := 1, int64(256)
			if mode == "conflict" {
				want, remaining = 0, 1
			}
			if err != nil || st.Logs != 257 || calls != want {
				t.Fatal(st, err, calls)
			}
			checkSchedule(t, s, routeSchedule(""), false)
			s.exchange = stored
			sendBatch(t, s, "log data")
			if st, err := s.store.Status(t.Context()); err != nil || st.Logs != remaining {
				t.Fatal(st, err)
			}
		})
	}
}

func TestIS10WireBudget(t *testing.T) {
	for _, format := range []protocol.Format{protocol.Line, protocol.ZBXD} {
		s := deliveryScheduler(t, ":memory:")
		s.hostname = "agent\\\"\n<&>"
		_, budget := envelope(s.hostname, "log data", sampleID())
		for _, delta := range []int{-1, 0, 1} {
			id := sampleID()
			item := protocol.LogEntry{SampleID: id, Message: "\\\"\n&"}
			raw, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			item.Message += strings.Repeat("x", budget-len(raw)+delta)
			err = enqueue(t.Context(), s.store, s.hostname, "log data", id, item, nil, 0)
			if delta == 1 {
				if !errors.Is(err, outbox.ErrRecordTooLarge) {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		s.exchange = func(req, out any) error {
			d := req.(delivery)
			raw, err := json.Marshal(d)
			if err != nil || len(d.Data) != 1 || len(raw) != 1<<20-2+calls {
				t.Fatal(len(raw), err)
			}
			var buf bytes.Buffer
			overhead := 1
			if format == protocol.ZBXD {
				overhead = 13
			}
			if err := format.Write(&buf, raw); err != nil || buf.Len() != len(raw)+overhead {
				t.Fatal(buf.Len(), err)
			}
			if b, err := format.Read(&buf, 1<<20); err != nil || !bytes.Equal(b, raw) {
				t.Fatal(len(b), err)
			}
			calls++
			return stored(req, out)
		}
		if _, err := s.drain(t.Context(), "log data", 8, time.Now().Add(time.Minute)); err != nil || calls != 2 {
			t.Fatal(err, calls)
		}
	}
}

// Run a schedule change inside SQLite's attempt transaction. The connection
// stays pinned to the same Store and the trigger never calls back into SQLite.
func TestIS10AdmissionDuringAttempt(t *testing.T) {
	for _, mode := range []string{"conflict", "proxy", "expired", "cancel", "before-write"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			db, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var s *Scheduler
			change := func() int {
				switch mode {
				case "cancel":
					cancel()
				case "expired":
					s.mu.Lock()
					s.permit.Until = 0
					s.mu.Unlock()
				default:
					addr := ""
					if mode == "conflict" {
						addr = "different:10052"
					}
					if err := s.applyChecks(t.Context(), routeSchedule(addr), false); err != nil {
						t.Error(err)
					}
				}
				return 0
			}
			err = conn.Raw(func(c any) error { return c.(*sqlite3.SQLiteConn).RegisterFunc("revoke", change, false) })
			if err != nil {
				t.Fatal(err)
			}
			if mode != "before-write" {
				_, err = conn.ExecContext(ctx, "CREATE TABLE attempts(id TEXT PRIMARY KEY,n INTEGER NOT NULL,due INTEGER NOT NULL); CREATE TEMP TRIGGER barrier AFTER INSERT ON attempts BEGIN SELECT revoke(); END")
				if err != nil {
					t.Fatal(err)
				}
			}
			if err = conn.Close(); err != nil {
				t.Fatal(err)
			}
			q, err := outbox.Open(ctx, db, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			if err = q.Bind(ctx, "srv", "vm", false); err != nil {
				t.Fatal(err)
			}
			var wire bytes.Buffer
			s = &Scheduler{store: q, hostname: "vm", directAddress: logsA, exchange: func(any, any) error { t.Error("fallback"); return nil }}
			s.exchangeLogs = func(req, out any) error {
				if mode != "before-write" {
					t.Error("stale exchange")
				}
				change()
				return exchangeMessage(&wire, protocol.Line, req, out)
			}
			checkSchedule(t, s, routeSchedule(logsA), false)
			s.permit = testPermit(1)
			id := prefix(s.permit.Namespace) + strings.Repeat("a", 64)
			if err = enqueue(ctx, q, "vm", "log data", id, protocol.LogEntry{SampleID: id}, nil, 0); err != nil {
				t.Fatal(err)
			}
			if err = s.deliver(ctx, "log data"); (err != nil) != (mode == "cancel") || wire.Len() != 0 {
				t.Fatal(mode, err, wire.Len())
			}
			if st, err := q.Status(t.Context()); err != nil || st.Logs != 1 {
				t.Fatal(st, err)
			}
		})
	}
}

func testPermit(gen int) protocol.LogPermit {
	return protocol.LogPermit{Namespace: protocol.LogNamespace{Installation: strings.Repeat("a", 32), Generation: fmt.Sprintf("%032x", gen)}, Until: time.Now().Add(time.Minute).UnixMilli()}
}

func TestIS10PermitBetweenBatches(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	s := deliveryScheduler(t, path)
	s.directAddress = logsA
	a, b := testPermit(1), testPermit(2)
	add := func(p protocol.LogPermit, n int) {
		for i := range n {
			id := prefix(p.Namespace) + fmt.Sprintf("%064x", i)
			if err := enqueue(t.Context(), s.store, s.hostname, "log data", id, protocol.LogEntry{SampleID: id}, nil, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(a, 257)
	add(b, 1)
	uuid := queueLog(t, s)
	calls := 0
	s.exchangeLogs = func(req, out any) error {
		if permit, ok := out.(*protocol.LogPermit); ok {
			*permit = a
			return nil
		}
		d := req.(delivery)
		calls++
		for _, raw := range d.Data {
			var e protocol.LogEntry
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			if e.SampleID != uuid.SampleID && !strings.HasPrefix(e.SampleID, prefix(s.permit.Namespace)) {
				t.Fatalf("invalid ID %s", e.SampleID)
			}
		}
		if calls == 1 {
			s.permit = b
		}
		return stored(req, out)
	}
	checkSchedule(t, s, routeSchedule(logsA), false)
	s.permit = a
	if _, err := s.drain(t.Context(), "log data", 8, time.Now().Add(time.Minute)); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	if st, err := s.store.Status(t.Context()); err != nil || st.Logs != 1 {
		t.Fatal(st, err)
	}
	s.permit.Until = 0
	sendBatch(t, s, "log data")
	s.exchange = stored
	queueSamples(t, s, "agent data", 1)
	sendBatch(t, s, "agent data")
	s.renewForDelivery(t.Context())
	if !protocol.ValidSampleID(s.logID()) || calls != 2 {
		t.Fatal(calls)
	}
	sendBatch(t, s, "log data")
	if st, err := s.store.Status(t.Context()); err != nil || st.Bytes != 0 || calls != 3 {
		t.Fatal(st, err, calls)
	}
}

func TestIS10IndependentSenders(t *testing.T) {
	for _, blocked := range []string{"agent data", "log data"} {
		t.Run(blocked, func(t *testing.T) {
			s := deliveryScheduler(t, ":memory:")
			other := "agent data"
			if other == blocked {
				other = "log data"
			}
			queueSamples(t, s, blocked, 257)
			entered := make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s.exchange = func(req, out any) error {
				if req.(delivery).Request == blocked {
					close(entered)
					<-ctx.Done()
					return ctx.Err()
				}
				return stored(req, out)
			}
			done := make(chan struct{})
			go func() { defer close(done); s.runDelivery(ctx, blocked) }()
			defer func() { cancel(); <-done }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			queueSamples(t, s, other, 1)
			checkSchedule(t, s, routeSchedule(""), true)
			if err := s.deliver(ctx, other); err != nil {
				t.Fatal(err)
			}
			if st, err := s.store.Status(ctx); err != nil || st.Bytes == 0 || (blocked == "log data" && st.MetricBytes != 0) || (blocked == "agent data" && st.Logs != 0) {
				t.Fatal(st, err)
			}
			cancel()
			<-done
			if _, err := s.drain(ctx, blocked, 8, time.Now().Add(time.Minute)); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestIS10LostAckRestart(t *testing.T) {
	ctx := t.Context()
	cfg := routeConfig()
	cfg.Logs.Autonomous = false
	path := filepath.Join(t.TempDir(), "queue.db")
	permit := testPermit(1)
	id := prefix(permit.Namespace) + strings.Repeat("a", 64)
	receipt := map[string]json.RawMessage{}
	attempts, renewals := 0, 0
	lost := errors.New("ack lost")
	receiver := func(req, out any) error {
		if p, ok := out.(*protocol.LogPermit); ok {
			renewals++
			*p = permit
			return nil
		}
		d := req.(delivery)
		attempts++
		var entry protocol.LogEntry
		if len(d.Data) != 1 || json.Unmarshal(d.Data[0], &entry) != nil || entry.SampleID != id {
			t.Fatal("unexpected replay")
		}
		if saved, ok := receipt[id]; ok {
			if !bytes.Equal(saved, d.Data[0]) {
				t.Fatal("payload changed")
			}
			return stored(req, out)
		}
		receipt[id] = d.Data[0]
		return lost
	}
	open := func() (*Scheduler, func()) {
		s, closeQueue := routeScheduler(t, path, cfg)
		s.directAddress, s.exchangeLogs = logsA, receiver
		checkSchedule(t, s, routeSchedule(logsA), false)
		return s, closeQueue
	}
	s, closeQueue := open()
	if err := enqueue(ctx, s.store, "vm", "log data", id, protocol.LogEntry{SampleID: id, Message: "original"}, nil, 0); err != nil {
		t.Fatal(err)
	}
	s.renewForDelivery(ctx)
	if err := s.deliver(ctx, "log data"); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	closeQueue()
	db := inspectQueue(t, path)
	var due int64
	if err := db.QueryRow("SELECT due FROM attempts WHERE id=? AND n=1", id).Scan(&due); err != nil || due == 0 {
		t.Fatal(err, due)
	}
	deadline := func(ms int64) {
		if _, err := db.Exec("UPDATE attempts SET due=? WHERE id=?", ms, id); err != nil {
			t.Fatal(err)
		}
	}
	deadline(time.Now().Add(time.Hour).UnixMilli())
	s, closeQueue = open()
	defer closeQueue()
	s.renewForDelivery(ctx)
	if renewals != 2 || !protocol.ValidSampleID(s.logID()) {
		t.Fatal("renewal or issuance")
	}
	if _, err := s.drain(ctx, "log data", 8, time.Now().Add(time.Minute)); err != nil || attempts != 1 {
		t.Fatal(err, attempts)
	}
	deadline(0)
	for _, flags := range [][2]bool{{false, true}, {true, false}, {false, false}} {
		resp := routeSchedule(logsA)
		resp.SupportsSampleResults, resp.SupportsLogResults = flags[0], flags[1]
		checkSchedule(t, s, resp, false)
		sendBatch(t, s, "log data")
	}
	if attempts != 1 {
		t.Fatal("sent without both ACK capabilities")
	}
	checkSchedule(t, s, routeSchedule(logsA), false)
	s.renewForDelivery(ctx)
	sendBatch(t, s, "log data")
	if st, err := s.store.Status(ctx); err != nil || st.Bytes != 0 || st.Logs != 0 || attempts != 2 || len(receipt) != 1 {
		t.Fatal(st, err, attempts, len(receipt))
	}
}
