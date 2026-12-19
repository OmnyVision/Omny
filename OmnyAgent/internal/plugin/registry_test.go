package plugin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRegistryPhysicalLimit(t *testing.T) {
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	defer close(release)
	p := func(key string) *fakePlugin {
		return &fakePlugin{keys: []string{key}, fn: func(string, []string) (string, error) { started <- struct{}{}; <-release; return "late", nil }}
	}
	reg := NewRegistry(p("a"), p("b"))
	var calls []*Call
	for _, key := range []string{"a", "b"} {
		for range 8 {
			ctx, cancel := context.WithCancel(t.Context())
			call, err := reg.TryStart(ctx, key)
			if err != nil || call == nil {
				cancel()
				t.Fatal("admission", err)
			}
			select {
			case <-started:
			case <-time.After(time.Second):
				cancel()
				t.Fatal("not started")
			}
			cancel()
			if _, err = call.Wait(ctx); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			select {
			case <-call.Done():
				t.Fatal("released while running")
			default:
			}
			calls = append(calls, call)
		}
		if c, err := reg.TryStart(t.Context(), key); err != nil || c != nil {
			t.Fatal("ninth active call")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		_, err := reg.Execute(ctx, key)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("passive bypass", err)
		}
	}
	for range calls {
		select {
		case release <- struct{}{}:
		case <-time.After(time.Second):
			t.Fatal("no worker")
		}
	}
	for _, call := range calls {
		select {
		case <-call.Done():
		case <-time.After(time.Second):
			t.Fatal("late sender blocked")
		}
	}
}

func TestRegistryNoAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := NewRegistry()
	if c, err := r.TryStart(ctx, "missing"); c != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if c, err := r.TryStart(t.Context(), "missing"); c != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestRegistryIndexedAliasesShareSlots(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	first := &fakePlugin{keys: []string{"a", "b"}, fn: func(key string, _ []string) (string, error) {
		if key == "b" {
			<-gate
		}
		return "first", nil
	}}
	second := &fakePlugin{keys: []string{"a", "c"}, fn: func(string, []string) (string, error) { return "second", nil }}
	var r Registry
	r.Register(first)
	r.Register(second)
	first.keys[0] = "changed"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if got, err := r.Execute(ctx, "a"); err != nil || got != "first" {
		t.Fatal(got, err)
	}
	for range 8 {
		if call, err := r.TryStart(ctx, "b"); call == nil || err != nil {
			t.Fatal("admission failed", err)
		}
	}
	if call, err := r.TryStart(ctx, "a"); call != nil || err != nil {
		t.Fatal("aliases bypassed shared limit", err)
	}
	if got, err := r.Execute(ctx, "c"); err != nil || got != "second" {
		t.Fatal(got, err)
	}
}
