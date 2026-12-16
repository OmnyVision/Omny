//go:build cgo

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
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
		"delivery": "waiting_for_schedule", "skipped_ranges": 0.0, "lost_measurements": 0.0, "source_errors": 0.0, "pending_logs": 1.0} {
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
