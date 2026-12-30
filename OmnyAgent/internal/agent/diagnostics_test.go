//go:build cgo

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

func TestIS11Windows(t *testing.T) {
	start := time.Unix(1800000000, 0)
	for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		in := streamInput{queue: outbox.Stream{Count: 1, Head: "x"}, headSince: start, limit: 8}
		got := describe(in, start.Add(2*time.Minute+offset))
		if (got.Reason == "stalled") != (offset >= 0) {
			t.Fatal(offset, got)
		}
		in = streamInput{loss: outbox.Incident{Since: start, Last: start, Reason: "queue_quota"}, limit: 8}
		got = describe(in, start.Add(time.Minute+offset))
		if (got.State == "idle") != (offset >= 0) {
			t.Fatal(offset, got)
		}
	}
}

func TestIS11StreamTransitions(t *testing.T) {
	s := deliveryScheduler(t, ":memory:")
	var watch DeliveryWatch
	now := time.Now()
	read := func() Diagnostics {
		st, err := s.store.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return s.Describe(&watch, st, now)
	}
	s.collectLogs = false
	if got := read(); got.Logs.State != "disabled" || got.Metrics.State != "idle" {
		t.Fatal(got)
	}
	s.collectLogs = true
	s.hasSources = false
	if got := read(); got.Logs.Reason != "no_sources" {
		t.Fatal(got)
	}
	s.hasSources = true
	queueSamples(t, s, "agent data", 2)
	queueSamples(t, s, "log data", 1)
	s.exchange = func(req, out any) error {
		d := req.(delivery)
		if err := stored(d, out); err != nil {
			return err
		}
		ack := out.(*protocol.InfoResponse)
		if len(ack.Results) == 2 {
			ack.Results[0].Status = "retry"
		}
		return nil
	}
	for _, k := range []string{"agent data", "log data"} {
		if err := s.deliver(t.Context(), k); err != nil {
			t.Fatal(err)
		}
	}
	got := read()
	if got.Logs.State != "idle" || got.Metrics.Pending != 1 || got.Metrics.Reason != "retry" || got.Metrics.LastACK == nil || got.Logs.LastACK == nil || got.Logs.Latency == nil {
		t.Fatal(got)
	}
	now = now.Add(stallWindow)
	if !read().Metrics.Stalled {
		t.Fatal("head not stalled")
	}
	queueSamples(t, s, "log data", 1)
	s.exchange = func(req, out any) error { return context.DeadlineExceeded }
	if err := s.deliver(t.Context(), "log data"); err == nil {
		t.Fatal("timeout")
	}
	s.store.SetLogPause("a", outbox.ErrLogQuota)
	got = read()
	if got.Logs.Reason != "timeout" || got.Logs.PauseReason != "log_quota" || got.Metrics.Reason != "retry" {
		t.Fatal(got)
	}
	if exchangeReason(errors.New("secret")) != "network" || ackReason(protocol.InfoResponse{}, 1, nil) != "missing_results" {
		t.Fatal("reason")
	}
	s.store.SetLogPause("a", nil)
	for _, k := range []string{"agent data", "log data"} {
		var id string
		if k == "agent data" {
			id = gotID(t, s, true)
		} else {
			id = gotID(t, s, false)
		}
		if err := s.store.Apply(t.Context(), "b", []outbox.Record{{ID: id}}, protocol.InfoResponse{Response: "success", BatchID: "b", Results: []protocol.SampleResult{{SampleID: id, Status: "stored"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(); got.Metrics.State != "idle" || got.Logs.State != "idle" {
		t.Fatal(got)
	}
}

func gotID(t *testing.T, s *Scheduler, metric bool) string {
	t.Helper()
	st, err := s.store.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if metric {
		return st.Metrics.Head
	}
	return st.LogStream.Head
}

func TestIS11ActiveDiagnostics(t *testing.T) {
	d := &plugin.Diagnostics{}
	s := fixtureScheduler(t, d, append(d.Keys(), "agent.ping")...)
	d.Counters = s.registry.Counters
	s.collect(t.Context())
	measurements(t, s, 3, 0)
	d.Read = func(string) (string, bool) { return "1", true }
	for i := range s.checks {
		s.checks[i].lastSent = time.Time{}
	}
	s.collect(t.Context())
	measurements(t, s, 12, 0)
	if c := s.registry.Counters(); c != (plugin.Counters{}) {
		t.Fatal(c)
	}
}

func TestIS11QuotaAndLoss(t *testing.T) {
	s := fixtureScheduler(t, plugin.NewAgentPlugin(), "agent.ping")
	st, err := s.store.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.store.Append(t.Context(), "agent data", "full", []byte("1"+strings.Repeat(" ", int(st.QueueLimit-1))), nil, 0); err != nil {
		t.Fatal(err)
	}
	s.collect(t.Context())
	st, err = s.store.Status(t.Context())
	if err != nil || st.Lost != 1 || st.Loss.Reason != "queue_quota" || st.OverQueueLimit {
		t.Fatal(st, err)
	}
	if percentage(0, 0) != nil || *percentage(9, 8) != 112.5 {
		t.Fatal("quota")
	}
}

func TestIS11DiagnosticAccess(t *testing.T) {
	cfg := config.Default()
	cfg.AllowKey = []string{"agent.queue.*"}
	cfg.DenyKey = []string{"agent.queue.oldest"}
	reg := plugin.NewRegistry()
	reg.Register(&plugin.Diagnostics{Counters: reg.Counters, Read: func(string) (string, bool) { return "11", true }})
	l := NewListener(reg, cfg, zerolog.Nop())
	for _, key := range []string{"agent.queue.oldest", "agent.logs.pending", "agent.queue.size[x]", "agent.queue.size[]"} {
		if got := l.execute(t.Context(), key); !protocol.IsNotSupported(got) {
			t.Fatal(key, got)
		}
	}
	if got := l.execute(t.Context(), "agent.queue.size"); got != "11" {
		t.Fatal(got)
	}
}

func TestIS11PermitObservation(t *testing.T) {
	s := deliveryScheduler(t, ":memory:")
	ns := protocol.LogNamespace{Installation: strings.Repeat("a", 32), Generation: strings.Repeat("b", 32)}
	now := time.Now()
	s.state.LogRoute = routeDirect
	st := outbox.Status{QueueLimit: 1024, LogLimit: 768, LogStream: outbox.Stream{Count: 1, Head: prefix(ns) + strings.Repeat("1", 64)}}
	var w DeliveryWatch
	if got := s.Describe(&w, st, now); got.Logs.Reason != "waiting_for_permit" || got.Logs.Pending != 1 {
		t.Fatal(got)
	}
	s.permit = protocol.LogPermit{Namespace: ns, Until: now.Add(protocol.LogPermitTTL).UnixMilli()}
	if got := s.Describe(&w, st, now); got.Logs.State != "pending" {
		t.Fatal(got)
	}
	if got := s.Describe(&w, st, now.Add(max(stallWindow, protocol.LogPermitTTL))); got.Logs.Reason != "waiting_for_permit" || !got.Logs.Stalled {
		t.Fatal(got)
	}
}
