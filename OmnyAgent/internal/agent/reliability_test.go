//go:build cgo

package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

func testScheduler(t *testing.T, reg *plugin.Registry, cfg config.Config, log zerolog.Logger, store *outbox.Store) *Scheduler {
	t.Helper()
	s, err := NewScheduler(reg, cfg, log, store)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func openQueue(t *testing.T, path string) (*outbox.Store, func()) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := outbox.Open(t.Context(), db, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	return s, func() { s.Close(); db.Close() }
}
func TestCollectorRestartAndLostAck(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	file := filepath.Join(dir, "syslog")
	dbfile := filepath.Join(dir, "agent.db")
	write := func(path, body string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	write(file, "preexisting\n")
	store, closeDB := openQueue(t, dbfile)
	cfg := config.Default()
	cfg.Hostname = "vm"
	c := &LogCollector{store: store, host: "vm"}
	src := logtail.NewCursorReader("vm", file, "syslog", store, sampleID)
	read := func() {
		t.Helper()
		if err := c.read(ctx, src); err != nil {
			t.Fatal(err)
		}
	}
	read()
	write(file, "marker-0")
	read()
	src.Close()
	closeDB()
	if err := os.Rename(file, file+".1"); err != nil {
		t.Fatal(err)
	}
	write(file+".1", "\n")
	var body strings.Builder
	for i := 1; i < 1500; i++ {
		fmt.Fprintf(&body, "marker-%d\n", i)
	}
	write(file, body.String())
	store, closeDB = openQueue(t, dbfile)
	defer closeDB()
	c.store = store
	src = logtail.NewCursorReader("vm", file, "syslog", store, sampleID)
	defer src.Close()
	for range 9 {
		read()
	}
	sched := testScheduler(t, nil, cfg, zerolog.Nop(), store)
	if err := sched.applyChecks(ctx, protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true}, false); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	lost := true
	counts := map[string]int{}
	lostIDs := map[string]bool{}
	sched.exchange = func(req, reply any) error {
		d := req.(delivery)
		raw, _ := json.Marshal(d)
		if len(raw)+1 > 1<<20 || len(d.Data) > 256 {
			t.Fatal("oversized batch")
		}
		ack := protocol.InfoResponse{BatchID: d.Batch, Response: "success"}
		for _, payload := range d.Data {
			var l protocol.LogEntry
			if err := json.Unmarshal(payload, &l); err != nil {
				t.Fatal(err)
			}
			if old, ok := seen[l.Message]; ok && old != l.SampleID {
				t.Fatal("unstable ID", l.Message)
			}
			counts[l.SampleID]++
			if lost {
				lostIDs[l.SampleID] = true
			}
			seen[l.Message] = l.SampleID
			ack.Results = append(ack.Results, protocol.SampleResult{SampleID: l.SampleID, Status: "stored"})
		}
		if lost {
			lost = false
			return errors.New("lost response")
		}
		*reply.(*protocol.InfoResponse) = ack
		return nil
	}
	if err := sched.deliver(ctx, "log data"); err == nil {
		t.Fatal("expected lost response")
	}
	for range 6 {
		if err := sched.deliver(ctx, "log data"); err != nil {
			t.Fatal(err)
		}
	}
	// The lost acknowledgment leaves the prefix eligible after its retry delay.
	time.Sleep(1100 * time.Millisecond)
	if err := sched.deliver(ctx, "log data"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1500 {
		t.Fatalf("got %d markers", len(seen))
	}
	for i := range 1500 {
		if seen[fmt.Sprintf("marker-%d", i)] == "" {
			t.Fatalf("missing %d", i)
		}
	}
	for id := range lostIDs {
		if counts[id] < 2 {
			t.Fatal("missing retry", id)
		}
	}
	st, err := store.Status(ctx)
	if err != nil || st.Bytes != 0 || st.Logs != 0 {
		t.Fatal(st, err)
	}
	rows, err := store.Pending(ctx, "log data", 1<<20)
	if err != nil || len(rows) != 0 {
		t.Fatal(len(rows), err)
	}
}

func TestActiveCollectionRestoresSchedule(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agent.db")
	cfg := config.Default()
	reg := plugin.NewRegistry(plugin.NewAgentPlugin())
	store, closeDB := openQueue(t, path)
	s := testScheduler(t, reg, cfg, zerolog.Nop(), store)
	schedule := protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true, Data: []protocol.ActiveCheckItem{{Key: "agent.ping", Delay: "1"}}}
	if err := s.applyChecks(ctx, schedule, true); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		s.checks[0].lastSent = time.Time{}
		s.collect(ctx)
	}
	closeDB()
	store, closeDB = openQueue(t, path)
	defer closeDB()
	s = testScheduler(t, reg, cfg, zerolog.Nop(), store)
	if err := s.restore(ctx); err != nil {
		t.Fatal(err)
	}
	if status := s.DeliveryStatus(); status.Delivery != "ready" || status.LogRoute != "proxy" {
		t.Fatal("delivery capabilities were not restored")
	}
	for range 6 {
		s.checks[0].lastSent = time.Time{}
		s.collect(ctx)
	}
	rows, err := store.Pending(ctx, "agent data", 1<<20)
	if err != nil || len(rows) != 12 {
		t.Fatal(len(rows), err)
	}
	for _, r := range rows {
		var d protocol.AgentData
		if err := json.Unmarshal(r.Payload, &d); err != nil || d.Clock <= 0 || d.SampleID != r.ID || d.Value != "1" {
			t.Fatal(d, err)
		}
	}
}

func TestDeliveryEncodedLimit(t *testing.T) {
	ctx := t.Context()
	s, closeDB := openQueue(t, filepath.Join(t.TempDir(), "agent.db"))
	defer closeDB()
	cfg := config.Default()
	cfg.Hostname = "host<with>escapes"
	sched := testScheduler(t, nil, cfg, zerolog.Nop(), s)
	if err := sched.applyChecks(ctx, protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true}, false); err != nil {
		t.Fatal(err)
	}
	id := sampleID()
	_, budget := envelope(cfg.Hostname, "agent data", id)
	d := protocol.AgentData{Host: cfg.Hostname, Key: "cpu", SampleID: id, Value: "<"}
	base, _ := json.Marshal(d)
	d.Value += strings.Repeat("x", budget-len(base))
	if err := enqueue(ctx, s, cfg.Hostname, "agent data", id, d, nil, 0); err != nil {
		t.Fatal(err)
	}
	d.Value += "x"
	d.SampleID = sampleID()
	if err := enqueue(ctx, s, cfg.Hostname, "agent data", d.SampleID, d, nil, 0); err != nil {
		t.Fatal(err)
	}
	sched.exchange = func(req, out any) error {
		b, err := json.Marshal(req)
		if err != nil || len(b)+1 != 1<<20 {
			t.Fatalf("encoded bytes %d err %v", len(b)+1, err)
		}
		ack := protocol.InfoResponse{BatchID: req.(delivery).Batch, Response: "success", Results: []protocol.SampleResult{{SampleID: id, Status: "stored"}}}
		*out.(*protocol.InfoResponse) = ack
		return nil
	}
	if err := sched.deliver(ctx, "agent data"); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status(ctx)
	if err != nil || st.Bytes != 0 || st.LastSuccess <= 0 || st.Rejected["record_too_large"] != 1 || st.RejectedBytes != int64(budget+1+len("record_too_large")) {
		t.Fatal(st, err)
	}
}

func TestCollectorFragmentsLineLimitAndCopytruncate(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	write := func(text string) {
		t.Helper()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	store, closeDB := openQueue(t, filepath.Join(dir, "agent.db"))
	defer closeDB()
	c := &LogCollector{store: store, host: "vm"}
	src := logtail.NewCursorReader(c.host, path, "app", store, sampleID)
	defer src.Close()
	read := func() {
		t.Helper()
		if err := c.read(ctx, src); err != nil {
			t.Fatal(err)
		}
	}
	write("preexisting\n")
	read()
	write("partial")
	read()
	rows, err := store.Pending(ctx, "log data", 1<<20)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after partial line: %d rows, err=%v", len(rows), err)
	}
	boundary := strings.Repeat("a", 64<<10)
	write(" line\n" + boundary + "\r\n" + boundary + "x\nok\n")
	read()
	if err := f.Truncate(0); err != nil {
		t.Fatal(err)
	}
	write("after truncate\n")
	read() // Detect the new generation.
	read() // Collect its first line.
	rows, err = store.Pending(ctx, "log data", 1<<20)
	want := []string{"partial line", boundary, "ok", "after truncate"}
	if err != nil || len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d, err=%v", len(rows), len(want), err)
	}
	for i, row := range rows {
		var entry protocol.LogEntry
		if err := json.Unmarshal(row.Payload, &entry); err != nil || entry.Message != want[i] {
			t.Fatalf("unexpected message at index %d, err=%v", i, err)
		}
	}
	st, err := store.Status(ctx)
	if err != nil || st.Skips != 1 {
		t.Fatalf("got %d skipped ranges, want 1, err=%v", st.Skips, err)
	}
}

func TestDoubleRotationAndCallbackRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "")
	s, closeDB := openQueue(t, filepath.Join(t.TempDir(), "queue"))
	defer closeDB()
	reader := logtail.NewCursorReader("host", path, "log", s, sampleID)
	defer reader.Close()
	var got []string
	read := func() {
		t.Helper()
		err := reader.ReadNew(t.Context(), func(record logtail.Line) error {
			line := record.Message()
			got = append(got, line)
			return s.Append(t.Context(), "log data", sampleID(), []byte("{}"), &record.Boundary, record.End)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	read()
	write(path, "A\n")
	rename(path, path+".2")
	write(path+".1", "B\n")
	write(path, "C\n")
	sentinel := errors.New("temporary")
	if err := reader.ReadNew(t.Context(), func(logtail.Line) error { return sentinel }); err != sentinel {
		t.Fatal(err)
	}
	for range 5 {
		read()
	}
	if strings.Join(got, ",") != "A,B,C" {
		t.Fatal(got)
	}
}

func TestFIFOIsRejectedWithoutWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	s, closeDB := openQueue(t, filepath.Join(t.TempDir(), "queue"))
	defer closeDB()
	reader := logtail.NewCursorReader("host", path, "pipe", s, sampleID)
	defer reader.Close()
	done := make(chan error, 1)
	go func() { done <- reader.ReadNew(t.Context(), nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted FIFO")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked opening FIFO")
	}
}

func TestLogLargerThanQueueDoesNotBlockNextLine(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	path := filepath.Join(dir, "log")
	db, err := sql.Open("sqlite3", filepath.Join(dir, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := outbox.Open(ctx, db, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	reader := logtail.NewCursorReader("host", path, "source", s, sampleID)
	defer reader.Close()
	collector := LogCollector{host: "host", store: s}
	if err = collector.read(ctx, reader); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.Repeat("x", 490)+"\n"+strings.Repeat("y", 300)+"\nshort\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Occupy space temporarily. The short line must be retried, while the oversized line is skipped once.
	if err = s.Append(ctx, "agent data", "filler", []byte(`"`+strings.Repeat("x", 440)+`"`), nil, 0); err != nil {
		t.Fatal(err)
	}
	if err = collector.read(ctx, reader); !errors.Is(err, outbox.ErrQueueQuota) {
		t.Fatalf("expected queue quota, got %v", err)
	}
	reader.Close()
	p, w, e := s.Checkpoint(ctx, "host\x00source\x00"+path)
	if e != nil || p.Offset != 792 || w == nil || *w != sha256.Sum256([]byte(strings.Repeat("y", 127)+"\n")) {
		t.Fatal(p, e)
	}
	filler, err := s.Pending(ctx, "agent data", 512)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Apply(ctx, "ack", filler, protocol.InfoResponse{BatchID: "ack", Response: "success", Results: []protocol.SampleResult{{SampleID: "filler", Status: "stored"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = collector.read(ctx, reader); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Pending(ctx, "log data", 512)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var msg protocol.LogEntry
	if err = json.Unmarshal(rows[0].Payload, &msg); err != nil || msg.Message != "short" {
		t.Fatal(msg, err)
	}
	reader.Close()
	writeLogFile(t, path, "new\n")
	if err = collector.read(ctx, reader); err != nil {
		t.Fatal(err)
	}
	assertLogMessages(t, s, "short", "new")
	var skipped int
	if err = db.QueryRow("SELECT count(*) FROM skips WHERE reason='record_too_large'").Scan(&skipped); err != nil || skipped != 2 {
		t.Fatal(skipped, err)
	}
}
