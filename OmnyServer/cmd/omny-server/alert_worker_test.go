package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"omny.dev/server/internal/config"
	"omny.dev/server/internal/store"
)

func TestAlertEventRoles(t *testing.T) {
	for _, role := range []string{"api", "worker", "all", ""} {
		cfg := config.Default()
		cfg.NATS.URL = ""
		cfg.Role = role
		for _, db := range []*store.Postgres{nil, {}} {
			var wg sync.WaitGroup
			ctx, cancel := context.WithCancel(t.Context())
			entered := make(chan struct{})
			startAlertWorker(cfg, db, &wg, func() { close(entered); <-ctx.Done() })
			cancel()
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("shutdown timeout")
			}
			want := role != "api" && db != nil
			select {
			case <-entered:
				if !want {
					t.Fatal("unexpected worker", role)
				}
			default:
				if want {
					t.Fatal("worker missing", role)
				}
			}
		}
	}
}
