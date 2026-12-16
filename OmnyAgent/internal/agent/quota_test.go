//go:build cgo && (linux || darwin)

package agent

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
