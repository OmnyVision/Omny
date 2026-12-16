//go:build cgo && (linux || darwin)

package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	shared "omny.dev/pkg/config"
	"omny.dev/pkg/protocol"
)

func reviewConfigCase1() config.Config {
	c := config.Default()
	c.ServerActive = "server.test:10051"
	c.Hostname = "vm"
	c.Logs.Enabled = true
	c.Logs.Sources = []shared.LogSource{{Name: "app", Path: "app.log"}}
	return c
}

func TestReviewLogsLeaveRoomForMetrics(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q, err := outbox.Open(ctx, db, 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	cfg := reviewConfigCase1()
	s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
	resp := protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, Data: []protocol.ActiveCheckItem{{Key: "agent.ping", Delay: "60"}}}
	if err = s.applyChecks(ctx, resp, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app.log")
	if err = os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	src := logtail.NewCursorReader(cfg.Hostname, path, "app", q, sampleID)
	defer src.Close()
	c := LogCollector{store: q, host: cfg.Hostname}
	if err = c.read(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.Repeat("x\n", 100)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.read(ctx, src); !errors.Is(err, outbox.ErrLogQuota) {
		t.Fatalf("want log quota pause, got %v", err)
	}
	s.collect(ctx)
	rows, err := q.Pending(ctx, "agent data", 4096)
	if err != nil {
		t.Fatal(err)
	}
	st, err := q.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || st.Lost != 0 || st.Logs == 0 || st.Skips != 0 {
		t.Fatalf("pending metrics=%d, pending logs=%d, bytes=%d, lost=%d, delivery=%q", len(rows), st.Logs, st.Bytes, st.Lost, s.DeliveryState())
	}
	var ping protocol.AgentData
	if err := json.Unmarshal(rows[0].Payload, &ping); err != nil || ping.Key != "agent.ping" || ping.Value != "1" || ping.SampleID != rows[0].ID {
		t.Fatal(ping, err)
	}
	s.exchange = func(req, reply any) error {
		d := req.(delivery)
		if d.Request != "agent data" || len(d.Data) != 1 || string(d.Data[0]) != string(rows[0].Payload) {
			t.Fatalf("unexpected delivery: %+v", d)
		}
		*reply.(*protocol.InfoResponse) = protocol.InfoResponse{Response: "success", BatchID: d.Batch,
			Results: []protocol.SampleResult{{SampleID: ping.SampleID, Status: "stored"}}}
		return nil
	}
	if err := s.deliver(ctx, "agent data"); err != nil {
		t.Fatal(err)
	}
	after, err := q.Status(ctx)
	if err != nil || after.MetricBytes != 0 || after.Bytes != st.Bytes-int64(len(rows[0].Payload)) || after.Logs != st.Logs || after.Lost != 0 || after.LastSuccess == 0 {
		t.Fatal(after, err)
	}
}
