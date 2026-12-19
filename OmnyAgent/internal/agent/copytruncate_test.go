//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omny.dev/agent/internal/logtail"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

func writeLogFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertLogMessages(t *testing.T, q *outbox.Store, want ...string) {
	t.Helper()
	rows, err := q.Pending(t.Context(), "log data", 1<<20)
	if err != nil || len(rows) != len(want) {
		t.Fatalf("rows %d want %d err %v", len(rows), len(want), err)
	}
	seen := map[string]bool{}
	for i, r := range rows {
		var entry protocol.LogEntry
		if json.Unmarshal(r.Payload, &entry) != nil || entry.Message != want[i] || r.ID == "" || entry.SampleID != r.ID || seen[r.ID] {
			t.Fatalf("invalid log at index %d", i)
		}
		seen[r.ID] = true
	}
}

func TestCopytruncateRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, initial, partial, data string
		restart                      bool
	}{
		{"growth", "old\n", "", "first\nsecond\n", false},
		{"restart", "old\n", "", "first\nsecond\n", true},
		{"equal", "old\n", "", "new\n", false},
		{"short", "old\n", "", "a\n", false},
		{"empty", "old\n", "", "", false},
		{"partial", "old\n", "frag", "first\nsecond\n", false},
		{"zero", "", strings.Repeat("x", 257), "first\nsecond\n", false},
		{"oversized", "", strings.Repeat("x", 1<<20) + "unread", "first\nsecond\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "app")
			dbfile := filepath.Join(dir, "db")
			ctx := t.Context()
			writeLogFile(t, path, tc.initial)
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			key := "vm\x00app\x00" + path
			var src *logtail.CursorReader
			var q *outbox.Store
			var finish func()
			open := func() {
				q, finish = openQueue(t, dbfile)
				src = logtail.NewCursorReader("vm", path, "app", q, sampleID)
			}
			closeAll := func() { src.Close(); finish() }
			open()
			defer func() { closeAll() }()
			read := func() {
				t.Helper()
				c := LogCollector{host: "vm", store: q}
				if err := c.read(ctx, src); err != nil {
					t.Fatal(err)
				}
			}
			read()
			read()
			initial, d, err := q.Checkpoint(ctx, key)
			if err != nil || d == nil || *d != sha256.Sum256([]byte(tc.initial)) || initial.Offset != int64(len(tc.initial)) {
				t.Fatal(initial, err)
			}
			assertLogMessages(t, q)
			if tc.partial != "" {
				writeLogFile(t, path, tc.initial+tc.partial)
				read()
			}
			writeLogFile(t, path, tc.data)
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatal("inode changed", err)
			}
			if tc.restart {
				closeAll()
				open()
			}
			read()
			read()
			data := tc.data
			if data == "" {
				assertLogMessages(t, q)
				data = "after\n"
				writeLogFile(t, path, data)
				read()
			}
			read()
			pos, d, err := q.Checkpoint(ctx, key)
			if err != nil || pos.Generation == initial.Generation || pos.Offset != int64(len(data)) || d == nil || *d != sha256.Sum256([]byte(data)) {
				t.Fatal(pos, err)
			}
			assertLogMessages(t, q, strings.Split(strings.TrimSuffix(data, "\n"), "\n")...)
			db := inspectQueue(t, dbfile)
			if len(data) == 13 {
				var n int
				if err := db.QueryRow("SELECT count(*) FROM log_ranges WHERE generation=? AND ((start=0 AND end=6) OR (start=6 AND end=13))", pos.Generation).Scan(&n); err != nil || n != 2 {
					t.Fatal(n, err)
				}
			}
			var markers int
			if err := db.QueryRow("SELECT count(*) FROM skips WHERE reason='copytruncate_rewrite' AND generation=? AND start=? AND end=start", initial.Generation, initial.Offset).Scan(&markers); err != nil {
				t.Fatal(err)
			}
			if tc.name == "growth" || tc.name == "restart" || tc.name == "equal" || tc.name == "partial" {
				if markers != 1 {
					t.Fatal(markers)
				}
			} else if markers != 0 {
				t.Fatal(markers)
			}
		})
	}
}

func TestIS8QuotaLineIdentity(t *testing.T) {
	for _, kind := range []string{"agent data", "log data"} {
		for _, prefix := range []string{"", "old\n"} {
			t.Run(kind+string(rune('0'+len(prefix))), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "app")
				writeLogFile(t, path, prefix)
				ctx := t.Context()
				db, err := sql.Open("sqlite3", path+"-queue")
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				q, err := outbox.Open(ctx, db, 1024)
				if err != nil {
					t.Fatal(err)
				}
				c := LogCollector{host: "vm", store: q}
				s := logtail.NewCursorReader("vm", path, "app", q, sampleID)
				defer func() { s.Close(); q.Close() }()
				now := time.Unix(100, 300)
				read := func() error { return c.readAt(ctx, s, func() time.Time { return now }) }
				if err = read(); err != nil {
					t.Fatal(err)
				}
				want, size := outbox.ErrLogQuota, 768
				if kind == "agent data" {
					want, size = outbox.ErrQueueQuota, 1024
				}
				if err = q.Append(ctx, kind, "filler", []byte("\""+strings.Repeat("x", size-2)+"\""), nil, 0); err != nil {
					t.Fatal(err)
				}
				key := "vm\x00app\x00" + path
				p, d, err := q.Checkpoint(ctx, key)
				if err != nil || d == nil {
					t.Fatal(err)
				}
				writeLogFile(t, path, prefix+"waiting\n")
				for range 2 {
					if err = read(); !errors.Is(err, want) {
						t.Fatal(err)
					}
					now = now.Add(time.Minute)
				}
				if got, w, e := q.Checkpoint(ctx, key); e != nil || got != p || w == nil || *w != *d {
					t.Fatal(got, e)
				}
				if o, e := q.Deferred(ctx, p); e != nil || !o.Time.Equal(time.Unix(100, 300)) {
					t.Fatal(o, e)
				}
				s.Close()
				q.Close()
				writeLogFile(t, path, prefix+"changed\n")
				q, err = outbox.Open(ctx, db, 1024)
				if err != nil {
					t.Fatal(err)
				}
				c.store = q
				s = logtail.NewCursorReader("vm", path, "app", q, sampleID)
				rows, err := q.Pending(ctx, kind, 2048)
				if err != nil || len(rows) != 1 {
					t.Fatal(err)
				}
				if err = q.Apply(ctx, "b", rows, protocol.InfoResponse{Response: "success", BatchID: "b", Results: []protocol.SampleResult{{SampleID: "filler", Status: "stored"}}}); err != nil {
					t.Fatal(err)
				}
				if err = read(); err != nil {
					t.Fatal(err)
				}
				assertLogMessages(t, q, "changed")
				rows, err = q.Pending(ctx, "log data", 2048)
				var m protocol.LogEntry
				if err != nil || len(rows) != 1 || json.Unmarshal(rows[0].Payload, &m) != nil || m.Clock != now.Unix() || m.NS != 300 {
					t.Fatal(m, err)
				}
				pos, err := q.Position(ctx, key)
				if err != nil || (pos.Generation == p.Generation) != (prefix != "") {
					t.Fatal(pos, err)
				}
				if _, err = q.Deferred(ctx, p); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestIS8CopytruncateWithBlockedPlugin(t *testing.T) {
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	scheduler := fixtureScheduler(t, checkFunc(func(ctx context.Context, _ []string) (string, error) { started <- ctx; <-release; return "late", nil }), "probe", "agent.ping")
	path := filepath.Join(t.TempDir(), "app")
	writeLogFile(t, path, "old\n")
	src := logtail.NewCursorReader("vm", path, "app", scheduler.store, sampleID)
	defer src.Close()
	c := LogCollector{host: "vm", store: scheduler.store}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := c.read(ctx, src); err != nil {
		t.Fatal(err)
	}
	done := asyncPass(scheduler, ctx)
	defer func() { cancel(); close(release); receive(t, done) }()
	child := receive(t, started)
	writeLogFile(t, path, "first\nsecond\n")
	for range 2 {
		if err := c.read(ctx, src); err != nil {
			t.Fatal(err)
		}
	}
	assertLogMessages(t, scheduler.store, "first", "second")
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		rows, err := scheduler.store.Pending(ctx, "agent data", 4096)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			break
		}
		select {
		case <-child.Done():
			t.Fatal("ping blocked")
		case <-tick.C:
		}
	}
	if m := measurements(t, scheduler, 1, 0)[0]; m.Key != "agent.ping" || child.Err() != nil {
		t.Fatal(m)
	}
	cancel()
	receive(t, done)
	measurements(t, scheduler, 1, 0)
}

func TestIS8RawLinesAndSkips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	dbfile := filepath.Join(dir, "q")
	ctx := t.Context()
	q, finish := openQueue(t, dbfile)
	defer finish()
	c := LogCollector{host: "vm", store: q}
	src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
	defer src.Close()
	read := func() {
		t.Helper()
		if err := c.read(ctx, src); err != nil {
			t.Fatal(err)
		}
	}
	writeLogFile(t, path, "")
	read()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw := ""
	var want []string
	for _, n := range []int{0, 127, 128, 129, 8192, 65535, 65536, 65537, 3} {
		text := strings.Repeat("x", n)
		if n == 3 {
			text = "猫"
		}
		for _, part := range []string{text + "\r", "\n"} {
			if _, err = f.WriteString(part); err != nil {
				t.Fatal(err)
			}
			raw += part
			read()
		}
		if n <= 65536 {
			want = append(want, text)
		}
		p, d, err := q.Checkpoint(ctx, "vm\x00app\x00"+path)
		if err != nil || p.Offset != int64(len(raw)) || d == nil || *d != sha256.Sum256([]byte(raw[max(0, len(raw)-128):])) {
			t.Fatal(n, p, err)
		}
		src.Close()
		read()
	}
	assertLogMessages(t, q, want...)
	var skipped int
	if err = inspectQueue(t, dbfile).QueryRow("SELECT count(*) FROM skips WHERE reason='line_too_large' AND end-start=65539").Scan(&skipped); err != nil || skipped != 1 {
		t.Fatal(skipped, err)
	}
}

func TestIS8BufferedLines(t *testing.T) {
	for _, rewrite := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "app")
		writeLogFile(t, path, "")
		q, finish := openQueue(t, ":memory:")
		src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
		t.Cleanup(func() { src.Close(); finish() })
		ctx := t.Context()
		var got []string
		read := func() {
			err := src.ReadNew(ctx, func(record logtail.Line) error {
				msg := record.Message()
				got = append(got, msg)
				if rewrite && len(got) == 1 {
					writeLogFile(t, path, "first\nsecond\n")
				}
				return q.Append(ctx, "log data", sampleID(), []byte("{}"), &record.Boundary, record.End)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		read()
		writeLogFile(t, path, strings.Repeat("x\n", 256)+"ghost\n")
		read()
		if !rewrite && len(got) != 256 {
			t.Fatal(len(got))
		}
		read()
		read()
		if rewrite {
			if strings.Join(got, "|") != "x|first|second" {
				t.Fatal(got)
			}
		} else if len(got) != 257 || got[256] != "ghost" {
			t.Fatal(len(got))
		}
	}
}

func TestIS8SourceErrorIsolation(t *testing.T) {
	dir := t.TempDir()
	dbfile := filepath.Join(dir, "db")
	q, finish := openQueue(t, dbfile)
	defer finish()
	c := LogCollector{host: "vm", store: q}
	for _, name := range []string{"bad", "good"} {
		path := filepath.Join(dir, name)
		writeLogFile(t, path, "old\n")
		src := logtail.NewCursorReader("vm", path, name, q, sampleID)
		c.sources = append(c.sources, src)
		c.collectSource(t.Context(), src)
		src.Close()
		writeLogFile(t, path, "old\n"+name+"\n")
	}
	defer c.Close()
	db := inspectQueue(t, dbfile)
	key := "vm\x00bad\x00" + c.sources[0].Path
	setVersion := func(v int) {
		t.Helper()
		if _, err := db.Exec("UPDATE cursor_fingerprint SET version=? WHERE source=?", v, key); err != nil {
			t.Fatal(err)
		}
	}
	setVersion(2)
	for _, src := range c.sources {
		c.collectSource(t.Context(), src)
	}
	if st, err := q.Status(t.Context()); err != nil || st.SourceErrors != 1 || st.Skips != 0 {
		t.Fatal(st, err)
	}
	assertLogMessages(t, q, "good")
	setVersion(1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.read(ctx, c.sources[0]); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if p, err := q.Position(t.Context(), key); err != nil || p.Offset != 4 {
		t.Fatal(p, err)
	}
	c.collectSource(t.Context(), c.sources[0])
	assertLogMessages(t, q, "good", "bad")
}

func TestIS8PinnedArchive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app")
	q, finish := openQueue(t, filepath.Join(dir, "db"))
	defer finish()
	src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
	defer src.Close()
	c := LogCollector{host: "vm", store: q}
	read := func() {
		t.Helper()
		if err := c.read(t.Context(), src); err != nil {
			t.Fatal(err)
		}
	}
	writeLogFile(t, path, "old\n")
	read()
	if err := os.Rename(path, path+".2"); err != nil {
		t.Fatal(err)
	}
	read()
	writeLogFile(t, path+".2", "first\n")
	writeLogFile(t, path+".1", "middle\n")
	writeLogFile(t, path, "current\n")
	read()
	src.Close()
	for range 5 {
		read()
	}
	assertLogMessages(t, q, "first", "middle", "current")
}
