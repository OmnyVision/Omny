//go:build cgo

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/health"
	"omny.dev/pkg/protocol"
)

func checkClose(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
}

func testReader(t *testing.T) (*statusReader, *outbox.Store, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkClose(t, db) })
	q, err := outbox.Open(t.Context(), db, 1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkClose(t, q) })
	reg := plugin.NewRegistry(plugin.NewAgentPlugin())
	s, err := agent.NewScheduler(reg, config.Default(), zerolog.Nop(), q)
	if err != nil {
		t.Fatal(err)
	}
	r := newStatusReader(q, s, reg)
	reg.Register(&plugin.Diagnostics{Counters: reg.Counters, Read: r.Read})
	return r, q, db
}

func runReader(t *testing.T, r *statusReader) func() {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func requestStatus(ctx context.Context, r *statusReader) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/status", nil))
	return w
}

func TestIS11ColdStart(t *testing.T) {
	r, q, _ := testReader(t)
	var n atomic.Int64
	started, release := make(chan struct{}), make(chan struct{})
	r.sample = func(ctx context.Context) (outbox.Status, error) {
		if n.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return outbox.Status{}, ctx.Err()
			}
		}
		return q.Sample(ctx)
	}
	stop := runReader(t, r)
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- requestStatus(ctx, r) }()
	cancel()
	if w := <-done; w.Body.Len() != 0 {
		t.Fatal(w.Body)
	}
	go func() { done <- requestStatus(t.Context(), r) }()
	close(release)
	if w := <-done; w.Code != 200 || n.Load() != 1 {
		t.Fatal(w.Code, n.Load())
	}
	for range statusSlots {
		r.slots <- struct{}{}
	}
	if w := requestStatus(t.Context(), r); w.Code != 503 || w.Body.String() != "queue unavailable\n" {
		t.Fatal(w.Body)
	}
	for range statusSlots {
		<-r.slots
	}
	stop()
	stop()
	if r.current.Load() != nil {
		t.Fatal("published after stop")
	}
}

func TestIS11Freshness(t *testing.T) {
	r, _, _ := testReader(t)
	s := r.refresh(t.Context(), agent.DeliveryWatch{})
	if s == nil {
		t.Fatal("initial")
	}
	s.at = time.Now().Add(-maxAge)
	r.current.Store(s)
	close(r.first)
	if w := requestStatus(t.Context(), r); w.Code != 503 {
		t.Fatal(w.Body)
	}
	if _, ok := r.Read("agent.queue.size"); ok {
		t.Fatal("stale key")
	}
}

func TestIS11SQLiteBusy(t *testing.T) {
	r, q, db := testReader(t)
	ctx := t.Context()
	runReader(t, r)
	<-r.first
	if r.fresh() == nil {
		t.Fatal("cold")
	}
	c, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, c)
	if _, err = c.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	until := func(ready bool) {
		deadline := time.Now().Add(2 * time.Second)
		for (r.fresh() != nil) != ready {
			if time.Now().After(deadline) {
				t.Fatal("fresh", ready)
			}
			time.Sleep(time.Millisecond)
		}
	}
	until(false)
	if w := requestStatus(ctx, r); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if _, err = c.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err = q.Append(ctx, "log data", "l", []byte("0"), nil, 0); err != nil {
		t.Fatal(err)
	}
	until(true)
	if got, ok := r.Read("agent.logs.pending"); !ok || got != "1" {
		t.Fatal(got, ok)
	}
}

func TestIS11LossHTTP(t *testing.T) {
	r, q, _ := testReader(t)
	runReader(t, r)
	<-r.first
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				w := requestStatus(t.Context(), r)
				var st outbox.Status
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || (st.Lost == 0) != (st.FirstLoss == 0) {
					t.Error(w.Code, w.Body)
					return
				}
				q.MetricLost()
			}
		})
	}
	wg.Wait()
	if v, ok := r.Read("agent.metrics.lost"); !ok || v != "400" {
		t.Fatal(v, ok)
	}
}

func TestIS11DiagnosticKeys(t *testing.T) {
	r, q, _ := testReader(t)
	ctx := t.Context()
	if _, err := r.registry.Execute(ctx, "agent.delivery.latency"); !errors.Is(err, plugin.ErrNoData) {
		t.Fatal(err)
	}
	for _, k := range []string{"agent data", "log data"} {
		if err := q.Append(ctx, k, k, []byte("0"), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	ack := protocol.InfoResponse{Response: "success", BatchID: "b", Results: []protocol.SampleResult{{SampleID: "agent data", Status: "stored"}}}
	if _, err := q.ApplyDelivery(ctx, "b", []outbox.Record{{ID: "agent data"}}, ack, time.Now()); err != nil {
		t.Fatal(err)
	}
	runReader(t, r)
	<-r.first
	if r.fresh() == nil {
		t.Fatal("no sample")
	}
	cfg := config.Default()
	cfg.AllowKey = []string{"agent.*"}
	listener := agent.NewListener(r.registry, cfg, zerolog.Nop())
	ln, err := listener.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	child, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- listener.Serve(child, ln) }()
	defer func() { cancel(); checkClose(t, ln); <-done }()
	for key, want := range map[string]string{"agent.queue.size": "1", "agent.queue.util": "0.09765625", "agent.queue.oldest": "0", "agent.logs.pending": "1", "agent.metrics.lost": "0", "agent.plugin.errors": "0", "agent.plugin.timeouts": "0", "agent.delivery.latency": ""} {
		if want == "" {
			var ok bool
			want, ok = r.Read(key)
			if !ok {
				t.Fatal(key)
			}
		}
		for _, f := range []protocol.Format{protocol.Line, protocol.ZBXD} {
			for _, plain := range []bool{false, true} {
				c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if err := c.SetDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				data := []byte(key)
				if !plain {
					data, _ = json.Marshal(protocol.PassiveRequest{Request: key})
				}
				if err = f.Write(c, data); err != nil {
					t.Fatal(err)
				}
				b, err := f.Read(c, 4096)
				checkClose(t, c)
				if err != nil {
					t.Fatal(err)
				}
				if !plain {
					var resp protocol.PassiveResponse
					if err = json.Unmarshal(b, &resp); err != nil {
						t.Fatal(err)
					}
					b = []byte(resp.Response)
				}
				if string(b) != want {
					t.Fatal(key, string(b), want)
				}
			}
		}
	}
}

func TestIS11HTTPDeadlines(t *testing.T) {
	if testing.Short() {
		t.Skip("real time socket deadlines")
	}
	mux := http.NewServeMux()
	mux.Handle("/", health.New().Handler())
	blocked := make(chan error, 1)
	mux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		_, err := io.CopyN(w, zeroReader{}, 64<<20)
		blocked <- err
	})
	srv := healthHTTP(t.Context(), mux)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	defer func() { checkClose(t, srv); <-done }()
	dial := func(data string) net.Conn {
		c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(c, data); err != nil {
			t.Fatal(err)
		}
		return c
	}
	partial := dial("GET /status HTTP/1.1\r\n")
	defer checkClose(t, partial)
	slow := dial("GET /status HTTP/1.1\r\nHost: localhost\r\n\r\n")
	defer checkClose(t, slow)
	client := http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := client.Get("http://" + ln.Addr().String() + path)
		if err != nil {
			t.Fatal(err)
		}
		checkClose(t, resp.Body)
		if resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
	}
	if _, err := partial.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	select {
	case err := <-blocked:
		var n net.Error
		if !errors.As(err, &n) || !n.Timeout() {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("write did not expire")
	}
}

type zeroReader struct{}

func (zeroReader) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestIS11CancelledClients(t *testing.T) {
	r, _, _ := testReader(t)
	started, exited := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	r.sample = func(ctx context.Context) (outbox.Status, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-ctx.Done()
		if calls.Load() == 1 {
			close(exited)
		}
		return outbox.Status{}, ctx.Err()
	}
	stop := runReader(t, r)
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	for range statusSlots {
		wg.Go(func() {
			if w := requestStatus(ctx, r); w.Body.Len() != 0 {
				t.Error(w.Body)
			}
		})
	}
	deadline := time.Now().Add(80 * time.Millisecond)
	for len(r.slots) != statusSlots {
		if time.Now().After(deadline) {
			t.Fatal("clients not admitted")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	wg.Wait()
	if calls.Load() != 1 || len(r.slots) != 0 {
		t.Fatal(calls.Load(), len(r.slots))
	}
	stop()
	<-exited
}

func TestIS11StopBeforeStart(t *testing.T) {
	r, q, _ := testReader(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Run(ctx)
	if r.fresh() != nil {
		t.Fatal("publication after cancellation")
	}
	if _, err := q.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
}
