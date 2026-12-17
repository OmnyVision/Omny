//go:build cgo

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

func TestQuotaStatus(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q, err := outbox.Open(ctx, db, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	sched, err := agent.NewScheduler(nil, config.Default(), zerolog.Nop(), q)
	if err != nil {
		t.Fatal(err)
	}
	handler := statusHandler(q, sched)
	read := func() map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/status", nil))
		var values map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &values); err != nil || w.Code != 200 {
			t.Fatal(w.Code, err)
		}
		return values
	}
	if err := q.Append(ctx, "log data", "l", []byte(`"1234"`), nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := q.Append(ctx, "agent data", "m", []byte("0"), nil, 0); err != nil {
		t.Fatal(err)
	}
	err = q.Append(ctx, "log data", "blocked", []byte("0"), nil, 0)
	if !errors.Is(err, outbox.ErrLogQuota) {
		t.Fatal(err)
	}
	q.SetLogPause("active", err)
	q.SetLogPause("quiet", nil)
	values := read()
	for k, want := range map[string]any{"queue_limit_bytes": 8.0, "metric_reserve_bytes": 2.0, "log_limit_bytes": 6.0,
		"pending_bytes": 7.0, "pending_metric_bytes": 1.0, "pending_log_bytes": 6.0, "paused_log_sources": 1.0, "log_pause_reason": "log_quota",
		"delivery": "waiting_for_schedule", "log_route": "waiting_for_schedule", "log_route_reason": "", "skipped_ranges": 0.0, "lost_measurements": 0.0, "source_errors": 0.0, "pending_logs": 1.0} {
		if values[k] != want {
			t.Errorf("%s=%v want %v", k, values[k], want)
		}
	}
	q.SetLogPause("active", nil)
	values = read()
	if values["paused_log_sources"] != 0.0 || values["log_pause_reason"] != "" {
		t.Fatal(values)
	}
}

func TestLogRouteStatus(t *testing.T) {
	for _, route := range []string{"proxy", "unsupported"} {
		t.Run(route, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			cfg := config.Default()
			cfg.ServerActive = ln.Addr().String()
			db, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			q, err := outbox.Open(ctx, db, 64)
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			sched, err := agent.NewScheduler(nil, cfg, zerolog.Nop(), q)
			if err != nil {
				t.Fatal(err)
			}
			handler := statusHandler(q, sched)
			read := func() agent.DeliveryStatus {
				t.Helper()
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest("GET", "/status", nil))
				var st agent.DeliveryStatus
				if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != 200 {
					t.Fatal(w.Code, err)
				}
				return st
			}
			resp := protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true, LogsAddress: "logs.test:10052"}
			data, err := json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.Save(ctx, "schedule/"+cfg.ServerActive+"/"+cfg.Hostname, data); err != nil {
				t.Fatal(err)
			}
			if st := read(); st.LogRoute != "waiting_for_schedule" {
				t.Fatal(st)
			}
			done := make(chan struct{})
			go func() { defer close(done); sched.Run(ctx) }()
			defer func() { cancel(); <-done }()
			// Receiving active checks establishes that Run has already restored the cached response.
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
			conn, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			raw, err := protocol.Line.Read(conn, 1<<20)
			var req protocol.ActiveChecksRequest
			if err != nil || json.Unmarshal(raw, &req) != nil || req.Request != "active checks" {
				t.Fatal(string(raw), err)
			}
			if st := read(); st.Delivery != "ready" || st.LogRoute != "conflict" || st.LogRouteReason != "missing_local_address" {
				t.Fatal(st)
			}
			resp.LogsAddress = ""
			resp.SupportsLogResults = route == "proxy"
			if err := (protocol.Reply{Writer: conn, Format: protocol.Line}).JSON(resp); err != nil {
				t.Fatal(err)
			}
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				st := read()
				if st.LogRoute == route {
					if st.Delivery != "ready" || st.LogRouteReason != "" {
						t.Fatal(st)
					}
					return
				}
				select {
				case <-ctx.Done():
					t.Fatal(st, ctx.Err())
				case <-ticker.C:
				}
			}
		})
	}
}
