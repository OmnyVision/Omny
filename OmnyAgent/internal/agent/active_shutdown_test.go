//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

func TestIS7BlockedAndShutdown(t *testing.T) {
	for _, mode := range []string{"deadline", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.Default()
			cfg.Timeout, cfg.ServerActive, cfg.Hostname = 1, "server.test:10051", "vm"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			q, closeQ := openQueue(t, ":memory:")
			defer closeQ()
			p := stuckPlugin{started: make(chan struct{}, 1), release: make(chan struct{})}
			s := testScheduler(t, plugin.NewRegistry(p, plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
			data := []protocol.ActiveCheckItem{{Key: "test.key", Delay: "1"}}
			if mode == "deadline" {
				data = append(data, protocol.ActiveCheckItem{Key: "agent.ping", Delay: "1"})
			}
			if err := s.applyChecks(ctx, protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, Data: data}, false); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { defer close(done); s.collect(ctx) }()
			released := false
			defer func() {
				cancel()
				if !released {
					close(p.release)
				}
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("collect cleanup stalled")
				}
			}()
			select {
			case <-p.started:
			case <-time.After(2 * time.Second):
				t.Fatal("no start")
			}
			if mode == "shutdown" {
				cancel()
			} else {
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Error("collect still blocked after 2s")
				}
				rows, err := q.Pending(t.Context(), "agent data", 1<<20)
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 {
					t.Errorf("before release: rows=%d, want 1 ping", len(rows))
				}
			}
			select {
			case <-done:
			case <-time.After(100 * time.Millisecond):
				t.Error("collect did not return before release")
			}
			close(p.release)
			released = true
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("no exit")
			}
			st, err := q.Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			rows, err := q.Pending(t.Context(), "agent data", 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, r := range rows {
				var d protocol.AgentData
				if err := json.Unmarshal(r.Payload, &d); err != nil {
					t.Fatal(err)
				}
				keys = append(keys, d.Key)
				if d.Key != "agent.ping" || d.Value != "1" || d.SampleID == "" || d.SampleID != r.ID {
					t.Errorf("unexpected metric %+v", d)
				}
			}
			t.Logf("after release: keys=%v lost=%d", keys, st.Lost)
			if mode == "shutdown" && (len(keys) != 0 || st.Lost != 0) {
				t.Error("shutdown misclassified")
			}
			if mode == "deadline" && (len(keys) != 1 || st.Lost != 1) {
				t.Error("expected one ping and one timeout loss")
			}
		})
	}
}
