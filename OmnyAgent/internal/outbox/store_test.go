//go:build cgo

package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"omny.dev/pkg/protocol"
)

func localStore(t *testing.T, path string) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := Open(context.Background(), db, 1024)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSQLiteRestart(t *testing.T) {
	ctx := context.Background()
	initial := Position{"auth", "generation-1", 50}
	if path := os.Getenv("OMNY_OUTBOX_TEST_DB"); path != "" {
		s := localStore(t, path)
		if err := s.Initialize(ctx, initial, sha256.Sum256(make([]byte, 50)), true); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(ctx, "log data", "log-1", []byte(`{"message":"first"}`), &LogBoundary{From: initial, Window: sha256.Sum256([]byte("first\n"))}, 56); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(ctx, "agent data", "metric-1", []byte(`{"value":"42"}`), nil, 0); err != nil {
			t.Fatal(err)
		}
		// Exit with a second, uncommitted cursor update and no graceful close.
		tx, err := s.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("UPDATE cursor SET position=100"); err != nil {
			t.Fatal(err)
		}
		os.Exit(23)
	}
	path := filepath.Join(t.TempDir(), "outbox.db")
	cmd := exec.Command(os.Args[0], "-test.run=^TestSQLiteRestart$")
	cmd.Env = append(os.Environ(), "OMNY_OUTBOX_TEST_DB="+path)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("writer exit: %s %v", output, err)
	}
	s := localStore(t, path)
	p, digest, err := s.Checkpoint(ctx, initial.Source)
	if digest == nil || *digest != sha256.Sum256([]byte("first\n")) {
		t.Fatal("lost committed fingerprint", err)
	}
	if err != nil || p.Offset != 56 {
		t.Fatal(p, err)
	}
	if err := s.Append(ctx, "log data", "stale", []byte(`{}`), &LogBoundary{From: initial}, 80); err == nil {
		t.Fatal("accepted stale cursor")
	}
	logs, err := s.Pending(ctx, "log data", 1024)
	if err != nil || len(logs) != 1 || logs[0].ID != "log-1" {
		t.Fatal(logs, err)
	}
	metrics, err := s.Pending(ctx, "agent data", 1024)
	if err != nil || len(metrics) != 1 || metrics[0].ID != "metric-1" {
		t.Fatal(metrics, err)
	}
	ack := protocol.InfoResponse{BatchID: "b", Response: "success", Results: []protocol.SampleResult{{SampleID: "log-1", Status: "stored"}, {SampleID: "foreign", Status: "stored"}}}
	if err := s.Apply(ctx, "b", logs, ack); err == nil {
		t.Fatal("accepted foreign result")
	}
	retry, err := s.Pending(ctx, "log data", 1024)
	if err != nil || len(retry) != 1 || retry[0].ID != logs[0].ID {
		t.Fatal(retry, err)
	}
	ack.Results = ack.Results[:1]
	if err := s.Apply(ctx, "b", logs, ack); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.Pending(ctx, "log data", 1024); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
}

func TestSQLiteQuotaAndPartialAck(t *testing.T) {
	ctx := t.Context()
	s := localStore(t, filepath.Join(t.TempDir(), "outbox.db"))
	p := Position{"syslog", "generation-1", 0}
	if err := s.Initialize(ctx, p, sha256.Sum256(nil), true); err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(strconv.Quote(strings.Repeat("x", 382)))
	for i, id := range []string{"a", "b"} {
		end := int64(i + 1)
		if err := s.Append(ctx, "log data", id, payload, &LogBoundary{From: p}, end); err != nil {
			t.Fatal(err)
		}
		p.Offset = end
	}
	if err := s.Append(ctx, "log data", "c", payload, &LogBoundary{From: p}, 3); !errors.Is(err, ErrQueueQuota) {
		t.Fatalf("want temporary total quota error, got %v", err)
	}
	if got, err := s.Position(ctx, p.Source); err != nil || got != p {
		t.Fatal(got, err)
	}
	batch, err := s.Pending(ctx, "log data", 2048)
	if err != nil || len(batch) != 2 {
		t.Fatal(len(batch), err)
	}
	ack := protocol.InfoResponse{BatchID: "b", Response: "success", Results: []protocol.SampleResult{
		{SampleID: "a", Status: ""}, {SampleID: "b", Status: "rejected", Reason: "invalid"},
	}}
	if err := s.Apply(ctx, "b", batch, ack); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	var reason string
	if err := s.conn.QueryRowContext(ctx, "SELECT payload,reason FROM rejected WHERE id='b'").Scan(&raw, &reason); err != nil || string(raw) != string(payload) || reason != "invalid" {
		t.Fatal(reason, err)
	}
	left, err := s.Pending(ctx, "log data", 2048)
	if err != nil || len(left) != 1 || left[0].ID != "a" {
		t.Fatal(len(left), err)
	}
	if err := s.Append(ctx, "log data", "c", payload, &LogBoundary{From: p}, 3); err != nil {
		t.Fatal(err)
	}
}

func TestRecipientBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	ctx := t.Context()
	s := localStore(t, path)
	if err := s.Append(ctx, "agent data", "a", []byte("{}"), nil, 0); err != nil {
		t.Fatal(err)
	}
	if s.Bind(ctx, "first", "host", false) == nil {
		t.Fatal("unowned legacy queue accepted")
	}
	if err := s.Bind(ctx, "first", "host", true); err != nil {
		t.Fatal(err)
	}
	other := localStore(t, path)
	if other.Bind(ctx, "second", "host", true) == nil || other.Bind(ctx, "first", "other", false) == nil {
		t.Fatal("ownership changed")
	}
	if err := other.Bind(ctx, "first", "host", false); err != nil {
		t.Fatal(err)
	}
	rows, err := other.Pending(ctx, "agent data", 100)
	if err != nil || len(rows) != 1 || rows[0].ID != "a" {
		t.Fatal(rows, err)
	}
}

func TestMixedAckAtRejectionQuota(t *testing.T) {
	s := localStore(t, filepath.Join(t.TempDir(), "agent.db"))
	s.limit = 8
	ctx := t.Context()
	if err := s.Reject(ctx, "agent data", "old", []byte("{}"), "reason"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := s.Append(ctx, "agent data", id, []byte("{}"), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Pending(ctx, "agent data", 32)
	if err != nil {
		t.Fatal(err)
	}
	ack := protocol.InfoResponse{Response: "success", BatchID: "batch", Results: []protocol.SampleResult{{SampleID: "a", Status: "rejected", Reason: "invalid"}, {SampleID: "b", Status: "stored"}}}
	if err := s.Apply(ctx, "batch", rows, ack); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(ctx)
	if err != nil || st.Bytes != 0 || st.RejectedOverflow != 1 || st.RejectedBytes != 8 || st.LastSuccess == 0 {
		t.Fatal(st, err)
	}
}

func TestExtendedLogRecipientFence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "agent.db")
	s := localStore(t, path)
	if err := s.Bind(ctx, "srv", "vm", false); err != nil {
		t.Fatal(err)
	}
	id := "ol1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 32) + ":" + strings.Repeat("c", 64)
	payload, err := json.Marshal(protocol.LogEntry{SampleID: id})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Append(ctx, "agent data", id, payload, nil, 0); err == nil {
		t.Fatal("extended metric")
	}
	if err = s.Append(ctx, "log data", id, payload, &LogBoundary{From: Position{Source: "missing"}}, 1); err == nil {
		t.Fatal("stale cursor")
	}
	check := func(expected string) {
		var recipient string
		if err = s.conn.QueryRowContext(ctx, "SELECT value FROM state WHERE key='recipient'").Scan(&recipient); err != nil || recipient != expected {
			t.Fatalf("binding %s %v", recipient, err)
		}
	}
	check(`["srv","vm"]`)
	if err = s.Append(ctx, "log data", id, payload, nil, 0); err != nil {
		t.Fatal(err)
	}
	check(`ol1:["srv","vm"]`)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = localStore(t, path)
	if err = s.Bind(ctx, "srv", "vm", false); err != nil {
		t.Fatal(err)
	}
	if err = s.Bind(ctx, "other", "vm", true); err == nil {
		t.Fatal("recipient changed")
	}
	rows, err := s.Pending(ctx, "log data", 1024)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatal(err)
	}
	if err = s.Apply(ctx, "batch", rows, protocol.InfoResponse{Response: "success", BatchID: "batch", Results: []protocol.SampleResult{{SampleID: id, Status: "stored"}}}); err != nil {
		t.Fatal(err)
	}
	check(`ol1:["srv","vm"]`)
}
