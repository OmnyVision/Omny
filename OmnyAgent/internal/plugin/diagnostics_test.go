package plugin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIS11ExecutionCounters(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{})
	r := NewRegistry(&fakePlugin{keys: []string{"slow", "broken"}, fn: func(k string, _ []string) (string, error) {
		if k == "slow" {
			close(started)
			<-gate
		}
		return "", errors.New("failure")
	}})
	r.Register(&Diagnostics{Counters: r.Counters})
	for _, key := range []string{"agent.queue.size", "agent.queue.size[]", "agent.queue.size[1]", "unknown", "broken"} {
		if _, err := r.Execute(t.Context(), key); err == nil {
			t.Fatal(key)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	call, err := r.TryStart(ctx, "slow")
	if err != nil || call == nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("not started")
	}
	if _, err = call.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	close(gate)
	<-call.Done()
	_, _ = call.Wait(t.Context())
	if got := r.Counters(); got != (Counters{1, 1}) {
		t.Fatal(got)
	}
	for _, key := range []string{"agent.plugin.errors", "agent.plugin.timeouts"} {
		if got, err := r.Execute(t.Context(), key); err != nil || got != "1" {
			t.Fatal(got, err)
		}
	}
}
