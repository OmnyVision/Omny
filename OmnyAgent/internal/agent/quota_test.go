//go:build cgo && (linux || darwin)

package agent

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

func TestQuotaPauseResume(t *testing.T)  { checkQuotaResume(t, false) }
func TestQuotaPauseRestart(t *testing.T) { checkQuotaResume(t, true) }

func checkQuotaResume(t *testing.T, restart bool) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "app")
	quiet := filepath.Join(dir, "quiet")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "")
	write(quiet, "")
	db, err := sql.Open("sqlite3", filepath.Join(dir, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := reviewConfigCase1()
	cfg.Logs.Sources[0].Path = path
	cfg.Logs.Sources = append(cfg.Logs.Sources, cfg.Logs.Sources[0])
	cfg.Logs.Sources[1].Name, cfg.Logs.Sources[1].Path = "quiet", quiet
	open := func() (*outbox.Store, *LogCollector) {
		t.Helper()
		s, err := outbox.Open(ctx, db, 1024)
		if err != nil {
			t.Fatal(err)
		}
		return s, NewLogCollector(cfg, zerolog.Nop(), s)
	}
	s, c := open()
	defer func() { c.Close(); s.Close() }()
	status := func() outbox.Status {
		t.Helper()
		st, err := s.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	pos := func() outbox.Position {
		t.Helper()
		p, err := s.Position(ctx, "vm\x00app\x00"+path)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	read := func() {
		for _, src := range c.sources {
			c.collectSource(ctx, src)
		}
	}
	read()
	var body strings.Builder
	const lines = 24
	for i := range lines {
		fmt.Fprintf(&body, "%03d\n", i)
	}
	write(path, body.String())
	read()
	paused := pos()
	first := status()
	if paused.Offset == 0 || paused.Offset >= int64(body.Len()) || paused.Offset != 4*first.Logs {
		t.Fatal(paused, first)
	}
	for range 3 {
		read()
		st := status()
		if pos() != paused || st.LogBytes != first.LogBytes || st.PausedSources != 1 || st.PauseReason != "log_quota" || st.SourceErrors != 0 || st.Skips != 0 {
			t.Fatal(pos(), st)
		}
	}
	want := lines
	if restart {
		c.Close()
		s.Close()
		if err := os.Rename(path, path+".1"); err != nil {
			t.Fatal(err)
		}
		write(path, "024\n")
		want++
		s, c = open()
		read()
		if pos() != paused {
			t.Fatalf("restart lost offset: %+v", pos())
		}
	}
	sched := testScheduler(t, nil, cfg, zerolog.Nop(), s)
	if err := sched.applyChecks(ctx, protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true}, false); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	sched.exchange = func(req, reply any) error {
		d := req.(delivery)
		ack := protocol.InfoResponse{Response: "success", BatchID: d.Batch}
		for _, raw := range d.Data {
			var line protocol.LogEntry
			if err := json.Unmarshal(raw, &line); err != nil {
				t.Fatal(err)
			}
			if seen[line.SampleID] || line.Message != fmt.Sprintf("%03d", len(seen)) {
				t.Fatalf("unexpected ID or line: %+v", line)
			}
			seen[line.SampleID] = true
			ack.Results = append(ack.Results, protocol.SampleResult{SampleID: line.SampleID, Status: "stored"})
		}
		*reply.(*protocol.InfoResponse) = ack
		return nil
	}
	for i := 0; i < want && len(seen) < want; i++ {
		if err := sched.deliver(ctx, "log data"); err != nil {
			t.Fatal(err)
		}
		read()
	}
	st := status()
	if len(seen) != want || st.Bytes != 0 || st.PausedSources != 0 || st.PauseReason != "" || st.Skips != 0 || st.Lost != 0 || st.SourceErrors != 0 {
		t.Fatal(len(seen), st)
	}
	if restart && pos().Offset != 4 || !restart && pos().Offset != int64(body.Len()) {
		t.Fatal(pos())
	}
	c.collectSource(ctx, logtail.NewCursorReader("vm", filepath.Join(dir, "missing"), "missing", s, sampleID))
	if status().SourceErrors != 1 {
		t.Fatal("missing source was not reported")
	}
}

func TestQuotaRetryKeepsOriginalTimestamp(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			path := filepath.Join(dir, "app.log")
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			cfg := reviewConfigCase1()
			cfg.Logs.Sources[0].Path = path
			var q *outbox.Store
			var c *LogCollector
			var db *sql.DB
			open := func() {
				t.Helper()
				var err error
				db, err = sql.Open("sqlite3", filepath.Join(dir, "agent.db"))
				if err != nil {
					t.Fatal(err)
				}
				q, err = outbox.Open(ctx, db, 4096)
				if err != nil {
					t.Fatal(err)
				}
				c = NewLogCollector(cfg, zerolog.Nop(), q)
			}
			closeQueue := func() { c.Close(); q.Close(); db.Close() }
			open()
			defer closeQueue()
			first := time.Unix(1_700_000_000, 99_999_999)
			now := first
			read := func() error { return c.readAt(ctx, c.sources[0], func() time.Time { return now }) }
			if err := read(); err != nil {
				t.Fatal(err)
			}
			message := strings.Repeat("x", 2929)
			data := "short\n" + message + "\n"
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := read(); !errors.Is(err, outbox.ErrLogQuota) {
				t.Fatalf("expected quota pause, got %v", err)
			}
			if restart {
				closeQueue()
				open()
			}
			rows, err := q.Pending(ctx, "log data", 4096)
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			ack := protocol.InfoResponse{Response: "success", BatchID: "batch", Results: []protocol.SampleResult{{SampleID: rows[0].ID, Status: "stored"}}}
			if err := q.Apply(ctx, "batch", rows, ack); err != nil {
				t.Fatal(err)
			}
			now = time.Unix(first.Unix(), 100_000_000)
			if err := read(); err != nil {
				t.Fatal(err)
			}
			if err := read(); err != nil {
				t.Fatal(err)
			}
			st, err := q.Status(ctx)
			if err != nil || st.Logs != 1 || st.Skips != 0 || st.LogBytes != 3072 {
				t.Fatalf("after retry: %+v, %v", st, err)
			}
			rows, err = q.Pending(ctx, "log data", 4096)
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			var entry protocol.LogEntry
			if err := json.Unmarshal(rows[0].Payload, &entry); err != nil {
				t.Fatal(err)
			}
			if entry.Clock != first.Unix() || entry.NS != int64(first.Nanosecond()) || entry.Message != message {
				t.Fatalf("got timestamp %d.%09d, message length %d", entry.Clock, entry.NS, len(entry.Message))
			}
			pos, err := q.Position(ctx, "vm\x00app\x00"+path)
			if err != nil || pos.Offset != int64(len(data)) {
				t.Fatal(pos, err)
			}
		})
	}
}
