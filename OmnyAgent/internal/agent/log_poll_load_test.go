//go:build integration && cgo && (darwin || linux)

package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	shared "omny.dev/pkg/config"
	"omny.dev/pkg/protocol"
)

// Exercise the actual polling loop alongside the two HTTP status clients.
// The receiver deliberately withholds the first ACK, then accepts the same IDs.
func TestIS67FileRecoveryLoad(t *testing.T) {
	for _, n := range []int{1, 50, 96} {
		if testing.Short() && n > 1 {
			break
		}
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			cfg := routeConfig()
			cfg.Logs.Enabled = true
			for i := range n {
				name := fmt.Sprintf("app%d", i)
				path := filepath.Join(dir, name)
				writeLogFile(t, path, "")
				cfg.Logs.Sources = append(cfg.Logs.Sources, shared.LogSource{Name: name, Path: path})
			}
			db, err := sql.Open("sqlite3", filepath.Join(dir, "agent.db"))
			checkPoll(t, err)
			defer closeQuotaResource(t, db)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			q, err := outbox.Open(ctx, db, 65536)
			checkPoll(t, err)
			defer closeQuotaResource(t, q)
			checkPoll(t, q.Bind(ctx, cfg.ServerActive, cfg.Hostname, false))
			s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
			checkSchedule(t, s, routeSchedule(""), false)
			c := s.LogCollector(cfg, zerolog.Nop(), q)
			for _, src := range c.sources {
				checkPoll(t, c.read(ctx, src))
			}
			defer c.Close()
			// Exceed the log share while leaving room under the total quota
			// even after the 95 smaller payloads have been admitted.
			first, pendingLine := strings.Repeat("a", 30000), strings.Repeat("b", 19500)
			want := map[string]string{first: "app0", pendingLine: "app0"}
			writeLogFile(t, c.sources[0].Path, first+"\n"+pendingLine+"\n")
			for _, src := range c.sources[1:] {
				want[src.Name] = src.Name
				writeLogFile(t, src.Path, src.Name+"\n")
			}
			updates := make(chan outbox.Status)
			stop := pollRecoveryStatus(t, q, updates)
			defer stop()
			wait := func(paused int, logs int64) outbox.Status {
				t.Helper()
				for {
					select {
					case <-ctx.Done():
						t.Fatalf("timeout waiting for paused=%d logs=%d", paused, logs)
					case st := <-updates:
						if st.SourceErrors != 0 || st.Lost != 0 || st.Skips != 0 || st.RejectedBytes != 0 {
							t.Fatal(st)
						}
						if st.PausedSources == paused && st.Logs == logs {
							return st
						}
					}
				}
			}
			var wg sync.WaitGroup
			start := time.Now()
			wg.Go(func() { c.Run(ctx) })
			finish := sync.OnceFunc(func() { cancel(); wg.Wait() })
			defer finish()
			st := wait(1, int64(n))
			if st.PauseReason != "log_quota" {
				t.Fatal(st)
			}
			delay := time.Since(start)
			pending := make(map[string]string)
			accepted := make(map[string]bool)
			online := false
			s.exchange = func(req, out any) error {
				d := req.(delivery)
				for _, raw := range d.Data {
					var e protocol.LogEntry
					checkPoll(t, json.Unmarshal(raw, &e))
					if e.SampleID == "" || accepted[e.SampleID] || want[e.Message] != e.Source || e.Source == "" {
						t.Fatal("wrong message or duplicate ID", e.SampleID)
					}
					if !online {
						pending[e.SampleID] = string(raw)
						continue
					}
					if original, ok := pending[e.SampleID]; ok && original != string(raw) {
						t.Fatal("changed payload")
					}
					delete(pending, e.SampleID)
					accepted[e.SampleID] = true
					delete(want, e.Message)
				}
				if !online {
					*out.(*protocol.InfoResponse) = protocol.InfoResponse{Response: "success", BatchID: d.Batch}
					return nil
				}
				return stored(req, out)
			}
			checkPoll(t, s.deliver(ctx, "log data"))
			if len(pending) != n {
				t.Fatal("first batch", len(pending))
			}
			// Wait until the retry is eligible while the real collector remains paused.
			for {
				st = wait(1, int64(n))
				ready, err := q.PendingLogs(ctx, 65536, "")
				checkPoll(t, err)
				if len(ready) == n {
					break
				}
			}
			t.Logf("sources=%d initial=%v age=%d goroutines=%d fd=%d", n, delay, st.Oldest, runtime.NumGoroutine(), idleDescriptors(t))
			online = true
			checkPoll(t, s.deliver(ctx, "log data"))
			committed := time.Now()
			if len(pending) != 0 {
				t.Fatal("initial IDs not acknowledged")
			}
			wait(0, 1)
			resumed := time.Since(committed)
			checkPoll(t, s.deliver(ctx, "log data"))
			if final := wait(0, 0); final.Bytes != 0 || len(want) != 0 || len(accepted) != n+1 {
				t.Fatal(final, len(want), len(accepted))
			}
			finish()
			t.Logf("resume=%v stored=%d repeat=%d final=0 fd_after_stop=%d", resumed, len(accepted), n, idleDescriptors(t))
		})
	}
}
