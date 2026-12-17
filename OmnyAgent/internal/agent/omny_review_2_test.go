//go:build cgo && (linux || darwin)

package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	shared "omny.dev/pkg/config"
	"omny.dev/pkg/protocol"
)

func TestReviewDirectLogsDoNotFallBackToMetrics(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "agent.db")
	q, closeQ := openQueue(t, path)
	defer closeQ()

	cfg := config.Default()
	cfg.Hostname = "vm"
	cfg.ServerActive = "server.test:10051"
	cfg.Logs.Enabled = true
	cfg.Logs.Address = ""
	cfg.Logs.Sources = []shared.LogSource{{Name: "app", Path: "app.log"}}
	if err := q.Bind(ctx, cfg.ServerActive, cfg.Hostname, false); err != nil {
		t.Fatal(err)
	}
	s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
	id := sampleID()
	entry := protocol.LogEntry{
		Host: cfg.Hostname, SampleID: id, Source: "app", Message: "hello",
	}
	if err := enqueue(ctx, q, cfg.Hostname, "log data", id, entry, nil, 0); err != nil {
		t.Fatal(err)
	}
	resp := protocol.ActiveChecksResponse{
		Response: "success", SupportsSampleResults: true, SupportsLogResults: true,
		LogsAddress: "logs.test:10052",
		Data:        []protocol.ActiveCheckItem{{Key: "agent.ping", Delay: "5"}},
	}
	if err := s.applyChecks(ctx, resp, true); err != nil {
		t.Fatalf("valid metric schedule rejected: %v", err)
	}

	logsOnMetrics, pings := 0, 0
	s.exchange = func(req, reply any) error {
		d, ok := req.(delivery)
		if !ok {
			t.Fatalf("unexpected request %T", req)
		}
		if d.Request == "log data" {
			logsOnMetrics++
			return errors.New("metrics endpoint does not accept logs")
		}
		if d.Request != "agent data" || len(d.Data) != 1 {
			t.Fatalf("unexpected metric batch: %+v", d)
		}
		var ping protocol.AgentData
		if err := json.Unmarshal(d.Data[0], &ping); err != nil {
			t.Fatal(err)
		}
		if ping.Key != "agent.ping" || ping.Value != "1" || ping.SampleID == "" {
			t.Fatalf("unexpected measurement: %+v", ping)
		}
		pings++
		*reply.(*protocol.InfoResponse) = protocol.InfoResponse{
			Response: "success", BatchID: d.Batch,
			Results: []protocol.SampleResult{{SampleID: ping.SampleID, Status: "stored"}},
		}
		return nil
	}

	// A blocked route may return a domain error or a no-op. Check its effects.
	for range 2 {
		t.Logf("blocked log delivery: %v", s.deliver(ctx, "log data"))
	}
	if logsOnMetrics != 0 {
		t.Errorf("log data reached ServerActive %d times", logsOnMetrics)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var attempts int
	if err := db.QueryRowContext(ctx,
		"SELECT count(*) FROM attempts WHERE id=?", id).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Errorf("local conflict recorded a network attempt for %s", id)
	}

	s.collect(ctx)
	if err := s.deliver(ctx, "agent data"); err != nil {
		t.Fatal(err)
	}
	st, err := q.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pings != 1 || st.Lost != 0 || st.MetricBytes != 0 || st.LastSuccess == 0 {
		t.Fatalf("metric delivery failed: pings=%d status=%+v", pings, st)
	}
	rows, err := q.Pending(ctx, "log data", 4096)
	if err != nil || len(rows) != 1 || rows[0].ID != id || st.Logs != 1 {
		t.Fatalf("original log not immediately pending: rows=%v status=%+v err=%v", rows, st, err)
	}
	var got protocol.LogEntry
	if err := json.Unmarshal(rows[0].Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.SampleID != id || got.Message != entry.Message || got.Host != cfg.Hostname {
		t.Fatalf("unexpected queued log: %+v", got)
	}
}
