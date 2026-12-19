//go:build cgo && (linux || darwin)

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

type periodicPlugin struct{}

func (periodicPlugin) Keys() []string { return []string{"slow"} }
func (periodicPlugin) Execute(ctx context.Context, key string, args []string) (string, error) {
	time.Sleep(150 * time.Millisecond)
	return "1", nil
}

// All workers are initially occupied. Count unique pings both in the
// acknowledged batches and in the SQLite tail using Go's virtual clock.
func TestReviewCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, finish := openQueue(t, ":memory:")
		defer finish()
		cfg := routeConfig()
		cfg.Timeout = 1
		s := testScheduler(t, plugin.NewRegistry(periodicPlugin{}, plugin.NewAgentPlugin()), cfg, zerolog.Nop(), q)
		plan := routeSchedule("")
		plan.Data = nil
		for i := range 4 {
			plan.Data = append(plan.Data, protocol.ActiveCheckItem{Key: fmt.Sprintf("slow[%d]", i), Delay: "1"})
		}
		plan.Data = append(plan.Data, protocol.ActiveCheckItem{Key: "agent.ping", Delay: "1"})
		checkSchedule(t, s, plan, true)
		start := time.Now()
		var pings []time.Duration
		seen := map[string]bool{}
		add := func(raw json.RawMessage) {
			var m protocol.AgentData
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Error(err)
			}
			if m.Key == "agent.ping" && !seen[m.SampleID] {
				pings = append(pings, time.Unix(m.Clock, m.NS).Sub(start))
				seen[m.SampleID] = true
			}
		}
		s.exchange = func(req, reply any) error {
			switch d := req.(type) {
			case protocol.ActiveChecksRequest:
				*reply.(*protocol.ActiveChecksResponse) = plan
				return nil
			case delivery:
				for _, raw := range d.Data {
					add(raw)
				}
				return stored(req, reply)
			}
			return fmt.Errorf("unexpected")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); s.Run(ctx) }()
		time.Sleep(9900 * time.Millisecond)
		synctest.Wait()
		cancel()
		receive(t, done)
		rows, err := q.Pending(t.Context(), "agent data", 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			add(r.Payload)
		}
		st, err := q.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("pings=%d at=%v lost=%d", len(pings), pings, st.Lost)
		if st.Lost != 0 {
			t.Errorf("unexpected loss: %d", st.Lost)
		}
		if len(pings) != 10 {
			t.Errorf("want 10 observations in 9.9s including startup")
		}
		for i := 1; i < len(pings); i++ {
			if pings[i]-pings[i-1] != time.Second {
				t.Fatalf("unexpected ping interval at %d: %v", i, pings)
			}
		}
	})
}

// A replacement must neither overlap the old call nor inherit its one-hour delay.
func TestReviewNewAssignment(t *testing.T) {
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("removeFirst_%t", remove), func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{}, 1)
			var calls atomic.Int32
			s := fixtureScheduler(t, checkFunc(func(ctx context.Context, _ []string) (string, error) {
				if calls.Add(1) == 1 {
					close(started)
					select {
					case <-release:
						return "old", nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				return "new", nil
			}))
			plan := planFor("probe")
			plan.Data[0].Delay = "3600"
			plan.Data[0].ItemID = 5
			checkSchedule(t, s, plan, true)
			done := asyncPass(s, t.Context())
			defer func() { close(release); receive(t, done) }()
			receive(t, started)
			if remove {
				checkSchedule(t, s, planFor(), true)
			}
			plan.Data[0].ItemID = 6
			checkSchedule(t, s, plan, true)
			s.collect(t.Context())
			if calls.Load() != 1 {
				t.Fatal("overlapping assignments")
			}
			measurements(t, s, 0, 0)
			release <- struct{}{}
			receive(t, done)
			measurements(t, s, 0, 0)
			s.collect(t.Context())
			if got := measurements(t, s, 1, 0)[0]; got.Value != "new" || calls.Load() != 2 {
				t.Fatal(got)
			}
		})
	}
}

// A lookup must not invoke even an unrelated plugin's Keys under the schedule lock.
type reviewKeysProbe struct {
	testPlugin
	calls   atomic.Int32
	armed   bool
	release chan struct{}
}

func (p *reviewKeysProbe) Keys() []string {
	p.calls.Add(1)
	if p.armed {
		<-p.release
	}
	return []string{"review.keys"}
}

func TestReviewKeysIsolation(t *testing.T) {
	p := &reviewKeysProbe{release: make(chan struct{})}
	s := fixtureScheduler(t, p, "agent.ping")
	p.armed = true
	ctx, cancel := context.WithCancel(t.Context())
	done := asyncPass(s, ctx)
	defer func() { cancel(); close(p.release); receive(t, done) }()
	status := make(chan struct{})
	go func() { defer close(status); s.DeliveryStatus() }()
	receive(t, status)
	receive(t, done)
	if p.calls.Load() != 1 {
		t.Fatal("expected a single registration-time Keys call")
	}
	if m := measurements(t, s, 1, 0)[0]; m.Key != "agent.ping" || m.Value != "1" {
		t.Fatal(m)
	}
}

// A candidate whose assignment or delay changes while the timer is armed
// must be checked against the new plan at admission.
func TestIS7WindowRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := fixtureScheduler(t, testPlugin{}, "agent.ping", "agent.version", "agent.hostname")
		for i := range s.checks {
			s.checks[i].lastSent = time.Now().Add(-500 * time.Millisecond)
		}
		ctx, cancel := context.WithCancel(t.Context())
		tick := time.NewTicker(collectionTick)
		defer tick.Stop()
		done := make(chan struct{})
		go func() { defer close(done); s.dispatch(ctx, tick.C) }()
		defer func() { cancel(); receive(t, done) }()
		synctest.Wait()
		plan := planFor("agent.ping", "agent.version", "agent.hostname")
		plan.Data[0].ItemID = 10
		plan.Data[1].Delay = "60"
		checkSchedule(t, s, plan, true)
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if got := measurements(t, s, 1, 0)[0]; got.Key != "agent.hostname" {
			t.Fatal(got)
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if got := measurements(t, s, 2, 0)[1]; got.Key != "agent.ping" {
			t.Fatal(got)
		}
	})
}
