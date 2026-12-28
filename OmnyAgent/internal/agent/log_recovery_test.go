//go:build cgo && (darwin || linux)

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

func TestIS67RestartDuringUnlinkWait(t *testing.T) {
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprintf("paused=%t", paused), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cfg := logTestConfig()
				path := filepath.Join(t.TempDir(), "app")
				cfg.Logs.Sources[0].Path = path
				writeLogFile(t, path, "old\n")
				db := inspectQueue(t, path+".db")
				open := func() (*outbox.Store, *LogCollector) {
					q, err := outbox.Open(ctx, db, 1024)
					checkPoll(t, err)
					return q, NewLogCollector(cfg, zerolog.Nop(), q)
				}
				q, c := open()
				defer func() { c.Close(); checkPoll(t, q.Close()) }()
				key := "vm\x00app\x00" + path
				read := func() { t.Helper(); checkPoll(t, c.read(ctx, c.sources[0])) }
				read()
				before, window, err := q.Checkpoint(ctx, key)
				checkPoll(t, err)
				writer, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
				checkPoll(t, err)
				t.Cleanup(func() { checkPoll(t, writer.Close()) })
				checkPoll(t, os.Remove(path))
				writeLogFile(t, path, "first\n")
				read()
				checkPoll(t, os.Rename(path, path+".1"))
				writeLogFile(t, path, "latest\n")
				time.Sleep(time.Second)
				if paused {
					checkPoll(t, q.Append(ctx, "log data", "full", []byte("0"+strings.Repeat(" ", 767)), nil, 0))
					_, err = writer.WriteString("unlinked\n")
					checkPoll(t, err)
					if err = c.read(ctx, c.sources[0]); !errors.Is(err, outbox.ErrLogQuota) {
						t.Fatal(err)
					}
				} else {
					read()
				}
				pos, w, err := q.Checkpoint(ctx, key)
				if err != nil || before != pos || w == nil || window == nil || *w != *window {
					t.Fatal(pos, err)
				}
				ids, err := q.Successors(ctx, pos)
				if err != nil || !ids.Unlinked || len(ids.IDs) != 2 {
					t.Fatal(ids, err)
				}
				c.Close()
				checkPoll(t, q.Close())
				q, c = open()
				if paused {
					confirmPoll(t, q, "full")
				}
				for range 6 {
					read()
				}
				assertLogMessages(t, q, "first", "latest")
				st, err := q.Status(ctx)
				var wantSkips int64
				if paused {
					wantSkips = 1
				}
				if err != nil || st.Skips != wantSkips {
					t.Fatal(st, err)
				}
				var count int
				checkPoll(t, db.QueryRow("SELECT count(*) FROM log_successors").Scan(&count))
				if count != 0 {
					t.Fatal("stale successor", count)
				}
			})
		})
	}
}

func TestIS67DeferredUUIDWithNewPermit(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cfg := logTestConfig()
				path := filepath.Join(t.TempDir(), "app")
				cfg.Logs.Sources[0].Path = path
				writeLogFile(t, path, "")
				db := inspectQueue(t, path+".db")
				s := Scheduler{hostname: cfg.Hostname, autonomous: true, state: DeliveryStatus{LogRoute: routeDirect}}
				var c *LogCollector
				open := func() {
					q, err := outbox.Open(ctx, db, 1024)
					checkPoll(t, err)
					checkPoll(t, q.Bind(ctx, cfg.ServerActive, cfg.Hostname, false))
					s.store = q
					c = s.LogCollector(cfg, zerolog.Nop(), q)
				}
				closeQueue := func() { c.Close(); checkPoll(t, s.store.Close()) }
				open()
				defer closeQueue()
				read := func() error { return c.read(ctx, c.sources[0]) }
				checkPoll(t, read())
				checkPoll(t, s.store.Append(ctx, "log data", "full", []byte("0"+strings.Repeat(" ", 127)), nil, 0))
				line := strings.Repeat("a", 590)
				writeLogFile(t, path, line+"\n")
				observed := time.Now()
				if err := read(); !errors.Is(err, outbox.ErrLogQuota) {
					t.Fatal(err)
				}
				if restart {
					closeQueue()
					open()
				}
				time.Sleep(time.Second)
				s.permit = protocol.LogPermit{Namespace: protocol.LogNamespace{Installation: strings.Repeat("1", 32), Generation: strings.Repeat("2", 32)}, Until: time.Now().Add(time.Minute).UnixMilli()}
				if !permitValid(s.permit, time.Now()) {
					t.Fatal("invalid fixture permit")
				}
				confirmPoll(t, s.store, "full")
				checkPoll(t, read())
				assertLogMessages(t, s.store, line)
				rows, err := s.store.PendingLogs(ctx, 4096, "")
				checkPoll(t, err)
				var e protocol.LogEntry
				checkPoll(t, json.Unmarshal(rows[0].Payload, &e))
				if !protocol.ValidSampleID(e.SampleID) || !time.Unix(e.Clock, e.NS).Equal(observed) {
					t.Fatal(e.SampleID, e.Clock, e.NS)
				}
				attempts := 0
				s.exchangeLogs = func(req, reply any) error {
					d := req.(delivery)
					if len(d.Data) != 1 || !bytes.Equal(d.Data[0], rows[0].Payload) {
						t.Fatal("changed replay")
					}
					attempts++
					if attempts == 1 {
						*reply.(*protocol.InfoResponse) = protocol.InfoResponse{Response: "success", BatchID: d.Batch}
						return nil
					}
					return stored(req, reply)
				}
				sendBatch(t, &s, "log data")
				time.Sleep(2 * time.Second)
				sendBatch(t, &s, "log data")
				st, err := s.store.Status(ctx)
				if err != nil || attempts != 2 || st.Logs != 0 || st.Skips != 0 {
					t.Fatal(attempts, st, err)
				}
			})
		})
	}
}

func TestIS67RotationChain(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		extraTick, restart, quota, rollback bool
	}{
		{name: "immediate"},
		{name: "one_more_tick", extraTick: true},
		{name: "restart", restart: true},
		{name: "quota", quota: true},
		{name: "restart_quota", restart: true, quota: true},
		{name: "rollback", rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				cfg := logTestConfig()
				path := filepath.Join(t.TempDir(), "app")
				cfg.Logs.Sources[0].Path = path
				writeLogFile(t, path, "A\n")
				db := inspectQueue(t, path+".db")
				var q *outbox.Store
				var stop func()
				start := func() {
					store, err := outbox.Open(ctx, db, 1024)
					checkPoll(t, err)
					q = store
					c := NewLogCollector(cfg, zerolog.Nop(), q)
					run, cancel := context.WithCancel(ctx)
					done := make(chan struct{})
					go func() { defer close(done); c.Run(run) }()
					stop = func() { cancel(); <-done; checkPoll(t, store.Close()) }
					synctest.Wait()
				}
				start()
				defer func() { stop() }()
				tick := func() { time.Sleep(time.Second); synctest.Wait() }
				rotate := func(msg string) {
					checkPoll(t, os.Rename(path, path+".1"))
					writeLogFile(t, path, msg+"\n")
				}
				checkPoll(t, os.Remove(path))
				writeLogFile(t, path, "B\n")
				tick()
				rotate("C")
				for range 4 {
					tick()
				}
				key := "vm\x00app\x00" + path
				var wantErrors uint64
				if tc.rollback {
					before, err := q.Position(ctx, key)
					checkPoll(t, err)
					_, err = db.Exec(`CREATE TRIGGER reject_transfer AFTER INSERT ON log_successors
						WHEN NEW.unlinked=0 BEGIN SELECT RAISE(ABORT,'rollback'); END`)
					checkPoll(t, err)
					tick()
					wantErrors++
					got, err := q.Position(ctx, key)
					checkPoll(t, err)
					chain, err := q.Successors(ctx, got)
					checkPoll(t, err)
					if got != before || !chain.Unlinked || len(chain.IDs) != 2 {
						t.Fatal(got, chain)
					}
					_, err = db.Exec("DROP TRIGGER reject_transfer")
					checkPoll(t, err)
				}
				tick()
				// B has been pinned but has not yet been read.
				p, err := q.Position(ctx, key)
				checkPoll(t, err)
				if p.Offset != 0 {
					t.Fatal(p)
				}
				assertLogMessages(t, q)
				if tc.extraTick {
					tick()
				}
				if tc.quota {
					checkPoll(t, q.Append(ctx, "log data", "full", []byte("0"+strings.Repeat(" ", 767)), nil, 0))
				}
				if tc.restart {
					stop()
					start()
				}
				rotate("D")
				if tc.quota {
					tick()
					st, err := q.Status(ctx)
					checkPoll(t, err)
					got, err := q.Position(ctx, key)
					checkPoll(t, err)
					if st.PausedSources != 1 || got != p {
						t.Fatal(st, got, p)
					}
					confirmPoll(t, q, "full")
				}
				for range 14 {
					tick()
				}
				assertLogMessages(t, q, "B", "C", "D")
				st, err := q.Status(ctx)
				checkPoll(t, err)
				if st.Skips != 0 || st.SourceErrors != wantErrors || st.PausedSources != 0 {
					t.Fatal(st)
				}
				var count int
				checkPoll(t, db.QueryRow("SELECT count(*) FROM log_successors").Scan(&count))
				if count != 0 {
					t.Fatal("stale successor", count)
				}
			})
		})
	}
}
