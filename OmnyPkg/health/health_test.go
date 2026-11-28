package health

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRegistryReady(t *testing.T) {
	r := New()
	r.Register(NewCheck("db", func(ctx context.Context) error { return nil }))
	r.Register(NewCheck("nats", func(ctx context.Context) error { return errors.New("disconnected") }))

	failures := r.Ready(context.Background())
	if len(failures) != 1 {
		t.Fatalf("expected 1 failure, got %d", len(failures))
	}
	if failures["nats"] != "unavailable" {
		t.Fatalf("unexpected failure: %v", failures)
	}
}

func TestHandlers(t *testing.T) {
	r := New()
	r.Register(NewCheck("db", func(ctx context.Context) error { return nil }))

	// Health всегда 200.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	r.HealthHandler()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d", rec.Code)
	}

	// Ready 200, когда всё готово.
	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec = httptest.NewRecorder()
	r.ReadyHandler()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d, body=%s", rec.Code, rec.Body.String())
	}

	// Ready 503 при сбое зависимости.
	r2 := New()
	r2.Register(NewCheck("db", func(ctx context.Context) error { return errors.New("down") }))
	req = httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec = httptest.NewRecorder()
	r2.ReadyHandler()(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestBlockedCheck(t *testing.T) {
	reg := New()
	blocked := make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(blocked) }) }
	defer unblock()
	started := make(chan struct{})
	var runs atomic.Int32
	reg.Register(NewCheck("spool", func(context.Context) error {
		if runs.Add(1) == 1 {
			close(started)
			<-blocked
		}
		return nil
	}))
	var fast atomic.Int32
	reg.Register(NewCheck("listener", func(context.Context) error {
		fast.Add(1)
		return nil
	}))

	first := make(chan *httptest.ResponseRecorder, 1)
	begin := time.Now()
	go func() {
		w := httptest.NewRecorder()
		reg.ReadyHandler()(w, httptest.NewRequest("GET", "/readyz", nil))
		first <- w
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("spool did not start")
	}
	for i := 0; i < 4; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		result := reg.Ready(ctx)
		cancel()
		if result["spool"] != "timeout" || result["listener"] != "timeout" {
			t.Fatalf("expired caller: %v", result)
		}
	}
	live := httptest.NewRecorder()
	reg.HealthHandler()(live, httptest.NewRequest("GET", "/healthz", nil))
	if live.Code != 200 || live.Body.String() != "{\"status\":\"ok\"}\n" {
		t.Fatalf("liveness: %s", live.Body.String())
	}
	select {
	case w := <-first:
		if w.Code != 503 || w.Body.String() != "{\"checks\":{\"spool\":\"timeout\"},\"status\":\"unavailable\"}\n" {
			t.Fatalf("readiness: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("blocked checker held HTTP request open")
	}
	if time.Since(begin) < 900*time.Millisecond || runs.Load() != 1 || fast.Load() != 1 {
		t.Fatalf("unexpected timing or executions: %v %d %d", time.Since(begin), runs.Load(), fast.Load())
	}
	unblock()
	if failures := reg.Ready(context.Background()); len(failures) != 0 || runs.Load() != 2 {
		t.Fatalf("recovery: %v, runs %d", failures, runs.Load())
	}
}

func TestCancellation(t *testing.T) {
	reg := New()
	started := make(chan struct{})
	reg.Register(NewCheck("db", func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan map[string]string, 1)
	go func() { done <- reg.Ready(ctx) }()
	<-started
	cancel()
	select {
	case result := <-done:
		if result["db"] != "timeout" {
			t.Fatal(result)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("request cancellation ignored")
	}
}

func TestReadinessRecoveryAndRedaction(t *testing.T) {
	const secret = "test-only-sensitive-dsn"
	var log bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(logger)
	reg := New()
	var failure error
	reg.Register(NewCheck("db", func(context.Context) error { return failure }))
	for _, code := range []int{200, 503, 200} {
		failure = nil
		if code == 503 {
			failure = errors.New(secret)
		}
		w := httptest.NewRecorder()
		reg.ReadyHandler()(w, httptest.NewRequest("GET", "/readyz", nil))
		if w.Code != code || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("status %d, body %s", w.Code, w.Body.String())
		}
	}
	if strings.Contains(log.String(), secret) || !strings.Contains(log.String(), "duration=") {
		t.Fatalf("unexpected diagnostic: %s", log.String())
	}
}

func TestOverallBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := New()
		var started atomic.Int32
		for _, name := range []string{"first", "second", "third"} {
			reg.Register(NewCheck(name, func(ctx context.Context) error {
				started.Add(1)
				<-ctx.Done()
				return ctx.Err()
			}))
		}
		begin := time.Now()
		result := reg.Ready(context.Background())
		if elapsed := time.Since(begin); elapsed != 2*time.Second || started.Load() != 2 {
			t.Fatalf("elapsed %s, started %d", elapsed, started.Load())
		}
		for _, name := range []string{"first", "second", "third"} {
			if result[name] != "timeout" {
				t.Fatalf("%s: %v", name, result)
			}
		}
	})
}
