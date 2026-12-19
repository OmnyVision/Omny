//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

func TestIS7RunRefresh(t *testing.T) {
	cfg := routeConfig()
	cfg.Timeout = 1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q, closeQ := openQueue(t, ":memory:")
	defer closeQ()
	p := stuckPlugin{started: make(chan struct{}, 32), release: make(chan struct{})}
	s := testScheduler(t, plugin.NewRegistry(p, plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
	plan := routeSchedule("")
	plan.Data = append([]protocol.ActiveCheckItem{{Key: "test.key", Delay: "1"}}, plan.Data...)
	checkSchedule(t, s, plan, true)
	s.refreshInterval = 50 * time.Millisecond
	var refresh atomic.Int32
	ids := make(chan string, 32)
	s.exchange = func(req, reply any) error {
		switch d := req.(type) {
		case protocol.ActiveChecksRequest:
			refresh.Add(1)
			*reply.(*protocol.ActiveChecksResponse) = plan
			return nil
		case delivery:
			for _, raw := range d.Data {
				var m protocol.AgentData
				if json.Unmarshal(raw, &m) != nil || d.Request != "agent data" || m.Key != "agent.ping" || m.Value != "1" || m.SampleID == "" {
					t.Errorf("unexpected payload %s", raw)
					return fmt.Errorf("unexpected payload")
				}
				select {
				case ids <- m.SampleID:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return stored(req, reply)
		}
		return fmt.Errorf("unexpected request %T", req)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("Run waited for stuck plugin")
		}
		close(p.release)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("cleanup stalled")
		}
	}()
	select {
	case <-p.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no slow call")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case id := <-ids:
			seen[id] = true
		case <-p.started:
			t.Fatal("overlapping slow calls")
		case <-timer.C:
			t.Fatalf("while blocked: refresh=%d, distinct pings=%d", refresh.Load(), len(seen))
		}
	}
	if refresh.Load() < 2 {
		t.Fatal("no repeated refresh")
	}
}
