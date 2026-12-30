//go:build cgo

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"omny.dev/agent/internal/agent"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
)

const (
	sampleInterval = 250 * time.Millisecond
	sampleBudget   = 120 * time.Millisecond
	firstWait      = 150 * time.Millisecond
	maxAge         = time.Second
	statusSlots    = 16
)

func healthHTTP(ctx context.Context, h http.Handler) *http.Server {
	return &http.Server{Handler: h, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10}
}

type snapshot struct {
	at       time.Time
	queue    outbox.Status
	rejected json.RawMessage
	watch    agent.DeliveryWatch
	util     float64
}

type statusReader struct {
	sample    func(context.Context) (outbox.Status, error)
	live      func(*outbox.Status)
	scheduler *agent.Scheduler
	registry  *plugin.Registry
	current   atomic.Pointer[snapshot]
	first     chan struct{}
	slots     chan struct{}
}

func newStatusReader(store *outbox.Store, sched *agent.Scheduler, reg *plugin.Registry) *statusReader {
	return &statusReader{sample: store.Sample, live: store.Live, scheduler: sched, registry: reg, first: make(chan struct{}), slots: make(chan struct{}, statusSlots)}
}

// Run is the sole publisher. A slow read never queues another refresh.
func (r *statusReader) Run(ctx context.Context) {
	var watch agent.DeliveryWatch
	first := true
	defer func() {
		r.current.Store(nil)
		if first {
			close(r.first)
		}
	}()
	for ctx.Err() == nil {
		next := r.refresh(ctx, watch)
		if ctx.Err() != nil {
			return
		}
		if next != nil {
			watch = next.watch
		}
		r.current.Store(next)
		if first {
			close(r.first)
			first = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(sampleInterval):
		}
	}
}

func (r *statusReader) refresh(ctx context.Context, watch agent.DeliveryWatch) *snapshot {
	at := time.Now()
	bounded, cancel := context.WithTimeout(ctx, sampleBudget)
	defer cancel()
	st, err := r.sample(bounded)
	if err != nil || bounded.Err() != nil {
		return nil
	}
	rejected, err := json.Marshal(st.Rejected)
	if err != nil || bounded.Err() != nil {
		return nil
	}
	st.Rejected = nil
	view := r.scheduler.Describe(&watch, st, time.Now())
	return &snapshot{at: at, queue: st, rejected: rejected, watch: watch, util: *view.Util}
}

func (r *statusReader) fresh() *snapshot {
	s := r.current.Load()
	if s == nil || time.Since(s.at) >= maxAge {
		return nil
	}
	return s
}

func (r *statusReader) Read(key string) (string, bool) {
	if key == "agent.metrics.lost" {
		var st outbox.Status
		r.live(&st)
		return strconv.FormatUint(st.Lost, 10), true
	}
	s := r.fresh()
	if s == nil {
		return "", false
	}
	switch key {
	case "agent.queue.size":
		return strconv.FormatInt(s.queue.Bytes, 10), true
	case "agent.queue.util":
		return strconv.FormatFloat(s.util, 'f', -1, 64), true
	case "agent.queue.oldest":
		return strconv.FormatInt(s.queue.Oldest, 10), true
	case "agent.logs.pending":
		return strconv.FormatInt(s.queue.Logs, 10), true
	case "agent.delivery.latency":
		if s.queue.Latency != nil {
			return strconv.FormatInt(*s.queue.Latency, 10), true
		}
	}
	return "", false
}

type statusResponse struct {
	outbox.Status
	agent.Diagnostics
	plugin.Counters
	Rejected json.RawMessage `json:"rejected_by_reason"`
	At       int64           `json:"snapshot_at"`
	Age      int64           `json:"snapshot_age_ms"`
	Stale    bool            `json:"stale"`
}

func (r *statusReader) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	unavailable := func() {
		if ctx.Err() == nil {
			http.Error(w, "queue unavailable", http.StatusServiceUnavailable)
		}
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	default:
		unavailable()
		return
	}
	select {
	case <-r.first:
	case <-ctx.Done():
		return
	case <-time.After(firstWait):
		unavailable()
		return
	}
	if ctx.Err() != nil {
		return
	}
	snap := r.fresh()
	if snap == nil {
		unavailable()
		return
	}
	st, watch := snap.queue, snap.watch
	r.live(&st)
	view := r.scheduler.Describe(&watch, st, time.Now())
	age := time.Since(snap.at)
	if age >= maxAge {
		unavailable()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(statusResponse{Status: st, Diagnostics: view, Counters: r.registry.Counters(), Rejected: snap.rejected, At: snap.at.Unix(), Age: age.Milliseconds()})
}
