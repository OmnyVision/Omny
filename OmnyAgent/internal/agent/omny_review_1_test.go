//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
		t.Fatalf("pending metrics=%d, pending logs=%d, bytes=%d, lost=%d, delivery=%q", len(rows), st.Logs, st.Bytes, st.Lost, s.DeliveryStatus().Delivery)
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

// Exercise the capability gate in Run with a full log allocation and a live metric recipient.
func TestQuotaSchedulerRunDeliversMetricsWhenLogsOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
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
	payload := []byte(`"` + strings.Repeat("x", 3070) + `"`)
	if err := q.Append(ctx, "log data", "log", payload, nil, 0); err != nil {
		t.Fatal(err)
	}
	s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), reviewConfigCase1(), zerolog.Nop(), q)
	schedule := protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: false,
		Data: []protocol.ActiveCheckItem{{Key: "agent.ping", Delay: "60"}}}
	// Start all workers with the cached capabilities; refresh returns the same schedule.
	if err := s.applyChecks(ctx, schedule, true); err != nil {
		t.Fatal(err)
	}
	pingSent := make(chan struct{}, 1)
	var logCalls atomic.Int32
	s.exchange = func(req, reply any) error {
		switch d := req.(type) {
		case protocol.ActiveChecksRequest:
			*reply.(*protocol.ActiveChecksResponse) = schedule
		case delivery:
			if d.Request == "log data" {
				logCalls.Add(1)
				return errors.New("log delivery offline")
			}
			var ping protocol.AgentData
			if d.Request != "agent data" || len(d.Data) != 1 || json.Unmarshal(d.Data[0], &ping) != nil || ping.Key != "agent.ping" || ping.Value != "1" || ping.SampleID == "" {
				t.Errorf("unexpected delivery: %+v", d)
				return errors.New("invalid metric")
			}
			*reply.(*protocol.InfoResponse) = protocol.InfoResponse{Response: "success", BatchID: d.Batch, Results: []protocol.SampleResult{{SampleID: ping.SampleID, Status: "stored"}}}
			select {
			case pingSent <- struct{}{}:
			default:
			}
		default:
			return fmt.Errorf("unexpected request %T", req)
		}
		return nil
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-pingSent:
	case <-ctx.Done():
		t.Fatal("scheduler did not deliver agent.ping")
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		st, err := q.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.LastSuccess != 0 {
			if st.MetricBytes != 0 || st.LogBytes != 3072 || st.Logs != 1 || st.Lost != 0 {
				t.Fatal(st)
			}
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("metric ACK was not committed")
		}
	}
	cancel()
	<-done
	if n := logCalls.Load(); n != 0 {
		t.Fatalf("sent %d log requests with log ACKs disabled", n)
	}
}
