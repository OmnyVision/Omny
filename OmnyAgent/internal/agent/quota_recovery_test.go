//go:build cgo && integration && (linux || darwin)

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

func closeQuotaResource(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

type pausedLine struct {
	position outbox.Position
	window   outbox.Digest
	deferred outbox.Observation
}

func readPausedLine(t *testing.T, q *outbox.Store, key string) pausedLine {
	t.Helper()
	pos, window, err := q.Checkpoint(t.Context(), key)
	if err != nil || window == nil || pos.Generation == "" {
		t.Fatal(pos, window, err)
	}
	obs, err := q.Deferred(t.Context(), pos)
	if err != nil || obs.Time.IsZero() {
		t.Fatal(obs, err)
	}
	return pausedLine{pos, *window, obs}
}

type quotaFixture struct {
	path    string
	lines   []string
	paused  pausedLine
	queued  []outbox.Record
	metrics []string
}

func TestIS10MixedQuotaRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			f := quotaFixture{
				path: filepath.Join(t.TempDir(), "app.log"),
				// The third line crosses the log limit but fits the overall quota with a ping.
				lines: []string{strings.Repeat("a", 128), strings.Repeat("b", 128), strings.Repeat("c", 128)},
			}
			if err := os.WriteFile(f.path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if restart {
				f.run(t, false)
			}
			f.run(t, true)
		})
	}
}

func (f *quotaFixture) run(t *testing.T, resume bool) {
	t.Helper()
	path := f.path
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cfg := logTestConfig()
	cfg.Logs.Sources[0].Path = path
	db, err := sql.Open("sqlite3", filepath.Join(filepath.Dir(path), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer closeQuotaResource(t, db)
	q, err := outbox.Open(ctx, db, 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer closeQuotaResource(t, q)
	if err = q.Bind(ctx, cfg.ServerActive, cfg.Hostname, false); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS collected(id TEXT PRIMARY KEY);
		CREATE TRIGGER IF NOT EXISTS track_metric AFTER INSERT ON queue WHEN NEW.kind='agent data'
		BEGIN INSERT INTO collected VALUES(NEW.id); END;`); err != nil {
		t.Fatal(err)
	}
	s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
	collector := s.LogCollector(cfg, zerolog.Nop(), q)
	defer collector.Close()
	read := func() { collector.collectSource(ctx, collector.sources[0]) }
	key := cfg.Hostname + "\x00app\x00" + path
	body := strings.Join(f.lines, "\n") + "\n"
	updates := make(chan outbox.Status)
	stop := pollRecoveryStatus(t, q, updates)
	defer stop()
	waitStatus := func(label string, ready func(outbox.Status) bool) outbox.Status {
		t.Helper()
		return waitQuotaStatus(t, ctx, updates, label, ready)
	}
	f.pause(t, q, key, body, read)
	isPaused := func(st outbox.Status) bool {
		return st.PausedSources == 1 && st.PauseReason == "log_quota" && st.Logs == 2
	}
	initial := waitStatus("log quota", isPaused)
	if initial.MetricReserve != 256 || initial.LogLimit != 768 || initial.LogBytes != int64(len(f.queued[0].Payload)+len(f.queued[1].Payload)) {
		t.Fatal(initial)
	}

	// The scheduler and both HTTP clients keep running while the log receiver
	// withholds its ACK. Only the test controls the collector's next read.
	receiver := quotaReceiver{holding: make(chan struct{}), release: make(chan struct{})}
	s.exchange = func(req, out any) error { return receiver.exchange(ctx, t, f, req, out) }
	var workers sync.WaitGroup
	workers.Go(func() { s.Run(ctx) })
	finish := sync.OnceFunc(func() { cancel(); workers.Wait() })
	defer finish()
	select {
	case <-ctx.Done():
		t.Fatal("no log delivery")
	case <-receiver.holding:
	}
	before := receiver.metrics.Load()
	waitStatus("metrics while paused", func(st outbox.Status) bool {
		return isPaused(st) && st.LogBytes == initial.LogBytes && receiver.metrics.Load() >= before+2
	})
	// Stop new metric checks and wait for the in-flight ACK to commit.
	plan := routeSchedule("")
	plan.Data = nil
	checkSchedule(t, s, plan, false)
	waitStatus("metric ACK", func(st outbox.Status) bool {
		return isPaused(st) && st.LastSuccess > 0 && st.MetricBytes == 0
	})
	for range 2 {
		read()
		if got := readPausedLine(t, q, key); got != f.paused {
			t.Fatalf("checkpoint moved during pause: %+v", got)
		}
	}
	t.Logf("paused offset=%d log_bytes=%d metrics=%d", f.paused.position.Offset, initial.LogBytes, receiver.metrics.Load())
	if !resume {
		finish()
		if st, err := q.Status(t.Context()); err != nil || !isPaused(st) || st.MetricBytes != 0 || st.Lost != 0 {
			t.Fatal(st, err)
		}
		return
	}
	close(receiver.release)
	waitStatus("committed log ACK", func(st outbox.Status) bool { return st.LogBytes == 0 && st.Logs == 0 && st.PausedSources == 1 })
	read()
	waitStatus("resumed and drained", func(st outbox.Status) bool {
		return st.PausedSources == 0 && st.PauseReason == "" && st.Bytes == 0 && st.Logs == 0
	})
	finish()
	f.checkDrained(t, db, q, key, len(body), receiver.accepted)
}

func (f *quotaFixture) checkDrained(t *testing.T, db *sql.DB, q *outbox.Store, key string, size int, accepted []protocol.LogEntry) {
	t.Helper()
	lines := f.lines
	if len(accepted) != len(lines) {
		t.Fatal("received", len(accepted))
	}
	seen := make(map[string]bool)
	for i, e := range accepted {
		if e.Message != lines[i] || e.SampleID == "" || seen[e.SampleID] || i < len(f.queued) && e.SampleID != f.queued[i].ID {
			t.Fatal("wrong line or ID", i, e)
		}
		seen[e.SampleID] = true
	}
	last := accepted[2]
	if !time.Unix(last.Clock, last.NS).Equal(f.paused.deferred.Time) {
		t.Fatal("deferred timestamp changed")
	}
	pos, err := q.Position(t.Context(), key)
	if err != nil || pos.Generation != f.paused.position.Generation || pos.Offset != int64(size) {
		t.Fatal(pos, err)
	}
	var pending int
	if err := db.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM queue)+(SELECT COUNT(*) FROM attempts)+
		(SELECT COUNT(*) FROM log_ranges)+(SELECT COUNT(*) FROM deferred_log_time)+(SELECT COUNT(*) FROM deferred_log_line)`).Scan(&pending); err != nil || pending != 0 {
		t.Fatal("pending rows", pending, err)
	}
	rows, err := db.QueryContext(t.Context(), "SELECT id FROM collected ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer closeQuotaResource(t, rows)
	var collected []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		collected = append(collected, id)
	}
	if err := rows.Err(); err != nil || !slices.Equal(collected, f.metrics) {
		t.Fatal(collected, f.metrics, err)
	}
	t.Logf("resumed offset=%d logs=%d metrics=%d pending=0", pos.Offset, len(accepted), len(collected))
}

func waitQuotaStatus(t *testing.T, ctx context.Context, updates <-chan outbox.Status, label string, ready func(outbox.Status) bool) outbox.Status {
	t.Helper()
	var st outbox.Status
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("%s: last status %+v", label, st)
		case st = <-updates:
			if st.Lost != 0 || st.Skips != 0 || st.SourceErrors != 0 || st.RejectedBytes != 0 || st.RejectedOverflow != 0 || st.LogBytes > st.LogLimit || st.Bytes > st.QueueLimit {
				t.Fatal(st)
			}
			if ready(st) {
				return st
			}
		}
	}
}

func (f *quotaFixture) pause(t *testing.T, q *outbox.Store, key, body string, read func()) {
	t.Helper()
	ctx, path, lines := t.Context(), f.path, f.lines
	if f.queued == nil {
		read()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		read()
		var err error
		f.queued, err = q.PendingLogs(ctx, 1024, "")
		if err != nil || len(f.queued) != 2 {
			t.Fatal(f.queued, err)
		}
		f.paused = readPausedLine(t, q, key)
		offset := len(body) - len(lines[2]) - 1
		if f.paused.position.Offset != int64(offset) || f.paused.window != sha256.Sum256([]byte(body[offset-outbox.WindowSize:offset])) ||
			f.paused.deferred.Length != int64(len(body)-offset) || f.paused.deferred.Digest != sha256.Sum256([]byte(body[offset:])) {
			t.Fatal(f.paused)
		}
	} else {
		if got := readPausedLine(t, q, key); got != f.paused {
			t.Fatalf("checkpoint changed after restart: %+v", got)
		}
		read()
	}
}

type quotaReceiver struct {
	holding, release chan struct{}
	metrics          atomic.Int64
	accepted         []protocol.LogEntry
}

func (r *quotaReceiver) exchange(ctx context.Context, t *testing.T, f *quotaFixture, req, out any) error {
	if _, ok := req.(protocol.ActiveChecksRequest); ok {
		*out.(*protocol.ActiveChecksResponse) = routeSchedule("")
		return nil
	}
	d := req.(delivery)
	if d.Request == "agent data" {
		for _, raw := range d.Data {
			var m protocol.AgentData
			if err := json.Unmarshal(raw, &m); err != nil || m.Key != "agent.ping" || m.Value != "1" {
				t.Error(m, err)
			}
			f.metrics = append(f.metrics, m.SampleID)
		}
		r.metrics.Add(int64(len(d.Data)))
		return stored(req, out)
	}
	if len(r.accepted) == 0 {
		if len(d.Data) != len(f.queued) {
			t.Errorf("unexpected batch size %d", len(d.Data))
		} else {
			for i, raw := range d.Data {
				if !bytes.Equal(raw, f.queued[i].Payload) {
					t.Errorf("pending log %d changed", i)
				}
			}
		}
		close(r.holding)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.release:
		}
	}
	for _, raw := range d.Data {
		var entry protocol.LogEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Error(err)
			return err
		}
		r.accepted = append(r.accepted, entry)
	}
	return stored(req, out)
}
