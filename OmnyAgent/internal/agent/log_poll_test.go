//go:build cgo && (darwin || linux)

package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"omny.dev/agent/internal/outbox"
	shared "omny.dev/pkg/config"
	"omny.dev/pkg/protocol"
)

func checkPoll(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func pollQueue(t *testing.T, attempts *atomic.Int64) *outbox.Store {
	t.Helper()
	ctx := t.Context()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "queue.db"))
	checkPoll(t, err)
	t.Cleanup(func() { checkPoll(t, db.Close()) })
	// Observe the successful total reservation even when the subsequent log
	// reservation rolls back. The counter is outside the SQLite transaction.
	conn, err := db.Conn(ctx)
	checkPoll(t, err)
	checkPoll(t, conn.Raw(func(c any) error {
		return c.(*sqlite3.SQLiteConn).RegisterFunc("reservation", func() int { attempts.Add(1); return 0 }, false)
	}))
	_, err = conn.ExecContext(ctx, `
 CREATE TABLE usage(bucket TEXT PRIMARY KEY,bytes INTEGER NOT NULL CHECK(bytes>=0));
 CREATE TEMP TRIGGER observe AFTER UPDATE OF bytes ON usage
 WHEN NEW.bucket='queue' AND NEW.bytes>OLD.bytes BEGIN SELECT reservation(); END;`)
	checkPoll(t, err)
	checkPoll(t, conn.Close())
	q, err := outbox.Open(ctx, db, 4096)
	checkPoll(t, err)
	t.Cleanup(func() { checkPoll(t, q.Close()) })
	checkPoll(t, q.Bind(ctx, "server.test:10051", "vm", false))
	return q
}

func confirmPoll(t *testing.T, q *outbox.Store, id string) {
	t.Helper()
	checkPoll(t, q.Apply(t.Context(), "ack", []outbox.Record{{ID: id}}, protocol.InfoResponse{
		Response: "success", BatchID: "ack", Results: []protocol.SampleResult{{SampleID: id, Status: "stored"}},
	}))
}

func TestIS67CollectorRun(t *testing.T) {
	for _, general := range []bool{false, true} {
		t.Run(fmt.Sprintf("general=%t", general), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts atomic.Int64
				q := pollQueue(t, &attempts)
				cfg := logTestConfig()
				path := filepath.Join(t.TempDir(), "a")
				cfg.Logs.Sources[0].Path = path
				cfg.Logs.Sources = append(cfg.Logs.Sources, shared.LogSource{Path: path + "b", Name: "small"})
				c := NewLogCollector(cfg, zerolog.Nop(), q)
				for _, src := range c.sources {
					writeLogFile(t, src.Path, "")
					checkPoll(t, c.read(t.Context(), src))
				}
				kind, size := "log data", 2700
				if general {
					kind, size = "agent data", 3800
				}
				fill := func(kind, id string, n int) {
					checkPoll(t, q.Append(t.Context(), kind, id, []byte("0"+strings.Repeat(" ", n-1)), nil, 0))
				}
				fill(kind, "full", size)
				writeLogFile(t, path, strings.Repeat("x", 450)+"\n")
				writeLogFile(t, path+"b", "small\n")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				go func() { defer close(done); c.Run(ctx) }()
				advance := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
				status := func() outbox.Status {
					st, err := q.Status(t.Context())
					checkPoll(t, err)
					if st.SourceErrors != 0 || st.Lost != 0 || st.Skips != 0 {
						t.Fatal(st)
					}
					return st
				}
				advance(0)
				reason := "log_quota"
				if general {
					reason = "queue_quota"
				}
				if st := status(); st.PauseReason != reason || st.PausedSources != 1 {
					t.Fatal(st)
				}
				p, err := q.Position(t.Context(), "vm\x00app\x00"+path)
				checkPoll(t, err)
				obs, err := q.Deferred(t.Context(), p)
				checkPoll(t, err)
				if p.Offset != 0 || obs.Length != 451 {
					t.Fatal(p, obs)
				}
				b, err := q.Position(t.Context(), "vm\x00small\x00"+path+"b")
				checkPoll(t, err)
				if b.Offset != 6 {
					t.Fatal(b)
				}
				advance(7 * time.Second)
				if !general {
					if attempts.Load() != 6 {
						t.Fatal("attempts including filler and B", attempts.Load())
					}
					for i := range 10 {
						id := fmt.Sprint(i)
						fill("agent data", id, 10)
						confirmPoll(t, q, id)
					}
					advance(500 * time.Millisecond)
					if attempts.Load() != 16 {
						t.Fatal("metric woke log quota", attempts.Load())
					}
					for i := range 10 {
						id := fmt.Sprint(i)
						fill("log data", id, 2)
						confirmPoll(t, q, id)
					}
					advance(500 * time.Millisecond)
					if attempts.Load() != 27 || status().PauseReason != reason {
						t.Fatal("burst not coalesced", attempts.Load())
					}
				}
				confirmPoll(t, q, "full")
				advance(releaseInterval - time.Millisecond)
				if status().PausedSources != 1 {
					t.Fatal("retried too soon")
				}
				advance(time.Millisecond)
				if st := status(); st.PausedSources != 0 || st.Logs != 2 {
					t.Fatal(st)
				}
				rows, err := q.PendingLogs(t.Context(), 4096, "")
				checkPoll(t, err)
				if len(rows) != 2 {
					t.Fatal(len(rows))
				}
				var line protocol.LogEntry
				checkPoll(t, json.Unmarshal(rows[1].Payload, &line))
				if line.Message != strings.Repeat("x", 450) || !time.Unix(line.Clock, line.NS).Equal(obs.Time) || line.SampleID != rows[1].ID {
					t.Fatal(line)
				}
				stopped := time.Now()
				cancel()
				<-done
				if !time.Now().Equal(stopped) {
					t.Fatal("waited for tick")
				}
				c.Close()
			})
		})
	}
}

func TestIS67SourceAliases(t *testing.T) {
	cfg := logTestConfig()
	path := filepath.Join(t.TempDir(), "file")
	writeLogFile(t, path, "")
	checkPoll(t, os.Link(path, path+"2"))
	cfg.Logs.Sources = []shared.LogSource{{Name: "a", Path: path}, {Name: "a", Path: path}, {Name: "b", Path: path}, {Name: "a", Path: path + "2"}}
	var buf bytes.Buffer
	q, finish := openQueue(t, ":memory:")
	defer finish()
	c := NewLogCollector(cfg, zerolog.New(&buf), q)
	defer c.Close()
	if len(c.sources) != 3 || len(cfg.Logs.Sources) != 4 || strings.Count(buf.String(), "\n") != 1 {
		t.Fatal(buf.String())
	}
	for _, field := range []string{"repeated_sources", "shared_paths", "aliased_files"} {
		if !strings.Contains(buf.String(), `"`+field+`":1`) {
			t.Fatal(buf.String())
		}
	}
	for _, s := range c.sources {
		checkPoll(t, c.read(t.Context(), s))
	}
	writeLogFile(t, path, "line\n")
	for _, s := range c.sources {
		checkPoll(t, c.read(t.Context(), s))
	}
	assertLogMessages(t, q, "line", "line", "line")
}

func TestIS67LowFD(t *testing.T) {
	if os.Getenv("OMNY_TEST_CHILD_FD") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIS67LowFD$")
		cmd.Env = append(os.Environ(), "OMNY_TEST_CHILD_FD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		return
	}
	cfg := logTestConfig()
	dir := t.TempDir()
	path := filepath.Join(dir, "good")
	cfg.Logs.Sources = []shared.LogSource{{Name: "good", Path: path}, {Name: "bad", Path: path + "b"}}
	writeLogFile(t, path, "")
	writeLogFile(t, path+"b", "")
	q, finish := openQueue(t, ":memory:")
	defer finish()
	var buf bytes.Buffer
	c := NewLogCollector(cfg, zerolog.New(&buf), q)
	defer c.Close()
	checkPoll(t, c.read(t.Context(), c.sources[0]))
	var lim syscall.Rlimit
	checkPoll(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim))
	lim.Cur = min(lim.Cur, 64)
	checkPoll(t, syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim))
	var held []*os.File
	for {
		f, err := os.Open(os.DevNull)
		if errors.Is(err, syscall.EMFILE) {
			break
		}
		checkPoll(t, err)
		held = append(held, f)
	}
	for range 4 {
		if reason := c.collectSource(t.Context(), c.sources[1]); reason != nil {
			t.Fatal("unexpected quota pause", reason)
		}
	}
	if strings.Count(buf.String(), "\n") != 1 || !strings.Contains(buf.String(), "too many open files") {
		t.Fatal(buf.String())
	}
	for _, f := range held {
		checkPoll(t, f.Close())
	}
	writeLogFile(t, path, "ok\n")
	for _, src := range c.sources {
		checkPoll(t, c.read(t.Context(), src))
	}
	assertLogMessages(t, q, "ok")
	c.Close()
}

func TestIS67PinnedRefusal(t *testing.T) {
	for _, mode := range []string{"unlink", "rename", "metadata failure"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cfg := logTestConfig()
				path := filepath.Join(t.TempDir(), "app")
				cfg.Logs.Sources[0].Path = path
				writeLogFile(t, path, "")
				dbPath := path + ".db"
				db := inspectQueue(t, dbPath)
				q, err := outbox.Open(ctx, db, 1024)
				checkPoll(t, err)
				defer func() { checkPoll(t, q.Close()) }()
				checkPoll(t, q.Bind(ctx, cfg.ServerActive, cfg.Hostname, false))
				const first = "pending"
				checkPoll(t, q.Append(ctx, "log data", "full", []byte("0"+strings.Repeat(" ", 767)), nil, 0))
				s := Scheduler{autonomous: true, state: DeliveryStatus{LogRoute: routeDirect}, permit: protocol.LogPermit{
					Namespace: protocol.LogNamespace{Installation: strings.Repeat("1", 32), Generation: strings.Repeat("2", 32)}, Until: time.Now().Add(time.Minute).UnixMilli(),
				}}
				c := s.LogCollector(cfg, zerolog.Nop(), q)
				defer c.Close()
				src := c.sources[0]
				checkPoll(t, c.read(ctx, src))
				w, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
				checkPoll(t, err)
				defer func() { checkPoll(t, w.Close()) }()
				_, err = w.WriteString(first + "\r\n")
				checkPoll(t, err)
				key := "vm\x00app\x00" + path
				p, d, err := q.Checkpoint(ctx, key)
				checkPoll(t, err)
				fail := mode == "metadata failure"
				if fail {
					_, err = db.ExecContext(ctx, "CREATE TRIGGER broken BEFORE INSERT ON deferred_log_line BEGIN SELECT RAISE(ABORT,'deferred failed'); END")
					checkPoll(t, err)
				}
				observed := time.Now()
				err = c.read(ctx, src)
				if fail {
					if err == nil || !strings.Contains(err.Error(), "deferred failed") {
						t.Fatal(err)
					}
					if _, err = q.Deferred(ctx, p); !errors.Is(err, sql.ErrNoRows) {
						t.Fatal(err)
					}
					_, err = db.ExecContext(ctx, "DROP TRIGGER broken")
					checkPoll(t, err)
				} else if !errors.Is(err, outbox.ErrLogQuota) {
					t.Fatal(err)
				}
				if mode == "rename" {
					checkPoll(t, os.Rename(path, path+".1"))
				} else {
					checkPoll(t, os.Remove(path))
				}
				time.Sleep(time.Second)
				if fail {
					observed = time.Now()
				}
				if err = c.read(ctx, src); !errors.Is(err, outbox.ErrLogQuota) {
					t.Fatal(err)
				}
				prev, err := q.Deferred(ctx, p)
				if err != nil || !prev.Time.Equal(observed) || prev.Length != 9 {
					t.Fatal(prev, err)
				}
				time.Sleep(time.Minute)
				writeLogFile(t, path, "new\n")
				if err = c.read(ctx, src); !errors.Is(err, outbox.ErrLogQuota) {
					t.Fatal(err)
				}
				if got, g, err := q.Checkpoint(ctx, key); err != nil || got != p || g == nil || d == nil || *g != *d {
					t.Fatal(got, err)
				}
				_, err = w.WriteString("late\n")
				checkPoll(t, err)
				s.autonomous = false
				confirmPoll(t, q, "full")
				checkPoll(t, c.read(ctx, src))
				time.Sleep(6 * time.Second)
				for range 3 {
					checkPoll(t, c.read(ctx, src))
				}
				rows, err := q.PendingLogs(ctx, 1024, "")
				if err != nil || len(rows) != 3 {
					t.Fatal(len(rows), err)
				}
				for i, want := range []string{first, "late", "new"} {
					var e protocol.LogEntry
					checkPoll(t, json.Unmarshal(rows[i].Payload, &e))
					if e.Message != want || e.SampleID != rows[i].ID || !protocol.ValidSampleID(e.SampleID) || time.Unix(e.Clock, e.NS).Equal(observed) != (i == 0) {
						t.Fatal(e)
					}
				}
			})
		})
	}
}

func TestIS67FallbackAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int64
		q := pollQueue(t, &attempts)
		cfg := logTestConfig()
		path := filepath.Join(t.TempDir(), "app")
		cfg.Logs.Sources[0].Path = path
		writeLogFile(t, path, "")
		c := NewLogCollector(cfg, zerolog.Nop(), q)
		defer c.Close()
		checkPoll(t, c.read(t.Context(), c.sources[0]))
		checkPoll(t, q.Append(t.Context(), "log data", "stale", []byte("{}"), nil, 0))
		confirmPoll(t, q, "stale")
		checkPoll(t, q.Append(t.Context(), "log data", "full", []byte("0"+strings.Repeat(" ", 3071)), nil, 0))
		writeLogFile(t, path, "waiting\n")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		synctest.Wait()
		for i, delay := range []time.Duration{1, 2, 4, 8, 8} {
			time.Sleep(delay*time.Second - time.Millisecond)
			synctest.Wait()
			if attempts.Load() != int64(i+3) {
				t.Fatal("unexpected attempts", i, attempts.Load())
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
		}
		if attempts.Load() != 8 {
			t.Fatal("no periodic retry", attempts.Load())
		}
		then := time.Now()
		cancel()
		<-done
		st, err := q.Status(t.Context())
		if !time.Now().Equal(then) || err != nil || st.PausedSources != 0 || st.Logs != 1 || st.SourceErrors != 0 {
			t.Fatal(st, err)
		}
		checkSourceFD(t, path, false)
		confirmPoll(t, q, "full")
		checkPoll(t, c.read(t.Context(), c.sources[0]))
		checkSourceFD(t, path, true)
		assertLogMessages(t, q, "waiting")
		c.Close()
		checkSourceFD(t, path, false)
	})
}

func checkSourceFD(t *testing.T, path string, open bool) {
	t.Helper()
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
	}
	var want syscall.Stat_t
	checkPoll(t, syscall.Stat(path, &want))
	// Darwin cannot stat all directory entries via fstatat on /dev/fd.
	f, err := os.Open(dir)
	checkPoll(t, err)
	entries, err := f.Readdirnames(-1)
	checkPoll(t, f.Close())
	checkPoll(t, err)
	count := 0
	for _, entry := range entries {
		fd, err := strconv.Atoi(entry)
		var st syscall.Stat_t
		if err == nil && syscall.Fstat(fd, &st) == nil && want.Dev == st.Dev && want.Ino == st.Ino {
			count++
		}
	}
	if count > 1 || (count == 1) != open {
		t.Fatalf("open=%t, source descriptors=%d", open, count)
	}
}
