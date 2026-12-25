//go:build cgo && integration

package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"

	"omny.dev/agent/internal/outbox"
	"omny.dev/pkg/protocol"
)

// Run with -tags=integration and -short for one smoke cycle. The full run
// reopens the same database and checks recovery while input continues.
func TestIS10RecoveryLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	version, _, _ := sqlite3.Version()
	t.Logf("sqlite=%s go=%s platform=%s/%s procs=%d pid=%d", version, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), os.Getpid())
	if testing.Short() {
		recoveryCycle(t, path, 1, 2, 3)
		return
	}
	for i, name := range []string{"metrics", "mixed", "mixed-restart"} {
		t.Run(name, func(t *testing.T) { recoveryCycle(t, path, i, 8, 8) })
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		fds := idleDescriptors(t)
		t.Logf("idle %s heap=%d objects=%d total_alloc=%d mallocs=%d goroutines=%d fd=%d", name, stats.HeapAlloc, stats.HeapObjects, stats.TotalAlloc, stats.Mallocs, runtime.NumGoroutine(), fds)
	}
}

func idleDescriptors(t *testing.T) int {
	t.Helper()
	if files, err := os.ReadDir("/dev/fd"); err == nil {
		return len(files)
	}
	// macOS may not support enumerating /dev/fd via ReadDir.
	out, err := exec.CommandContext(t.Context(), "lsof", "-nP", "-p", fmt.Sprint(os.Getpid()), "-Ff").Output()
	if err != nil {
		t.Logf("descriptor sampling unavailable: %v", err)
		return -1
	}
	n := 0
	for line := range bytes.Lines(out) {
		if len(line) > 1 && line[0] == 'f' && line[1] >= '0' && line[1] <= '9' {
			n++
		}
	}
	return n
}

type recoveryRecord struct {
	kind   string
	raw    []byte
	start  time.Time
	calls  int
	stored bool
}

type recoveryReceiver struct {
	t       *testing.T
	mu      sync.Mutex
	online  bool
	records map[string]*recoveryRecord
}

func (r *recoveryReceiver) exchange(req, out any) error {
	if _, ok := req.(protocol.ActiveChecksRequest); ok {
		*out.(*protocol.ActiveChecksResponse) = protocol.ActiveChecksResponse{Response: "success", SupportsSampleResults: true, SupportsLogResults: true}
		return nil
	}
	d := req.(delivery)
	invalid := func(err error) error { r.t.Error(err); return err }
	if len(d.Data) == 0 || len(d.Data) > 256 || d.Batch == "" {
		return invalid(errors.New("invalid delivery"))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ack := protocol.InfoResponse{Response: "success", BatchID: d.Batch}
	seen := make(map[string]bool, len(d.Data))
	for _, raw := range d.Data {
		var item struct {
			ID string `json:"sample_id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return invalid(err)
		}
		v := r.records[item.ID]
		if seen[item.ID] || v == nil || v.kind != d.Request || !bytes.Equal(v.raw, raw) || v.stored {
			return invalid(fmt.Errorf("unexpected, changed or duplicate ID %q", item.ID))
		}
		seen[item.ID] = true
		v.calls++
		if r.online {
			v.stored = true
			ack.Results = append(ack.Results, protocol.SampleResult{SampleID: item.ID, Status: "stored"})
		}
	}
	if !r.online {
		return errors.New("receiver offline")
	}
	*out.(*protocol.InfoResponse) = ack
	return nil
}

type recoveryStream struct {
	kind            string
	latency         []time.Duration
	queued, backlog int
	age, backlogAge time.Duration
	firstBelow      time.Duration
}

func recoveryCycle(t *testing.T, path string, cycle, outage, recovery int) {
	setup := time.Now()
	s, closeQueue := routeScheduler(t, path, routeConfig())
	defer closeQueue()
	db := inspectQueue(t, path)
	receiver := recoveryReceiver{t: t, records: make(map[string]*recoveryRecord)}
	s.exchange = receiver.exchange
	// Warm the status path and install a valid proxy schedule before either
	// worker runs, so opening the queue isn't included in the measured input.
	s.refresh(t.Context())
	initial, err := s.store.Status(t.Context())
	if err != nil || initial.Bytes != 0 || s.DeliveryStatus().LogRoute != routeProxy {
		t.Fatal(initial, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	workers.Go(func() { s.Run(ctx) })
	defer func() { cancel(); workers.Wait() }()
	stopPolling := pollRecoveryStatus(t, s.store, nil)
	defer stopPolling()
	t.Logf("setup=%v", time.Since(setup))

	const rate = 300
	streams := []recoveryStream{{kind: "agent data"}}
	if cycle != 0 {
		streams = append(streams, recoveryStream{kind: "log data"})
	}
	started := time.Now()
	var restored time.Time
	for sec := 0; sec < outage+recovery; sec++ {
		if sec == outage {
			receiver.mu.Lock()
			receiver.online = true
			receiver.mu.Unlock()
			restored = time.Now()
		}
		for tick := range rate {
			i := sec*rate + tick
			time.Sleep(time.Until(started.Add(time.Duration(i) * time.Second / rate)))
			for stream := range streams {
				flow := &streams[stream]
				kind := flow.kind
				id := fmt.Sprintf("%08d-0000-4000-8000-%012d", cycle, 2*i+stream)
				now := time.Now()
				var value any = protocol.AgentData{Host: "vm", Key: "agent.ping", Value: "1", Clock: now.Unix(), SampleID: id}
				if stream == 1 {
					value = protocol.LogEntry{Host: "vm", Source: "app", Severity: "INFO", Message: "ok", Clock: now.Unix(), SampleID: id}
				}
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				receiver.mu.Lock()
				receiver.records[id] = &recoveryRecord{kind: kind, raw: raw, start: now}
				receiver.mu.Unlock()
				begin := time.Now()
				if err := s.store.Append(ctx, kind, id, raw, nil, 0); err != nil {
					t.Fatalf("append %s: %v", id, err)
				}
				flow.latency = append(flow.latency, time.Since(begin))
			}
		}
		for i := range streams {
			flow := &streams[i]
			kind := flow.kind
			n, size, first := recoveryDepth(t, db, kind)
			flow.queued = n
			age, clock := time.Duration(0), int64(0)
			if first != "" {
				v := receiver.records[first]
				if v == nil {
					t.Fatalf("unexpected queue ID %s", first)
				}
				age, clock = time.Since(v.start), v.start.Unix()
			}
			t.Logf("t=%.3f kind=%s queued=%d bytes=%d oldest=%d age_ms=%d", time.Since(started).Seconds(), kind, n, size, clock, age.Milliseconds())
			flow.age = age
			if sec < outage {
				if n != len(flow.latency) {
					t.Fatalf("%d accepted during outage, %d remain", len(flow.latency), n)
				}
				flow.backlog = n
				flow.backlogAge = age
			} else if n <= rate && flow.firstBelow == 0 {
				flow.firstBelow = time.Since(restored)
			}
		}
	}
	feeding := time.Since(started)
	for {
		st, err := s.store.Status(ctx)
		if err != nil || st.Lost != 0 || st.RejectedBytes != 0 || st.RejectedOverflow != 0 {
			t.Fatal(st, err)
		}
		if st.Bytes == 0 {
			break
		}
		if time.Since(restored) > 45*time.Second {
			t.Fatalf("did not drain: %+v", st)
		}
		time.Sleep(25 * time.Millisecond)
	}
	drain := time.Since(restored)
	stopPolling()
	cancel()
	workers.Wait()
	for i := range streams {
		flow := &streams[i]
		kind := flow.kind
		n, size, _ := recoveryDepth(t, db, kind)
		unique, repeats := 0, 0
		for id, v := range receiver.records {
			if v.kind != kind {
				continue
			}
			if !v.stored {
				t.Fatalf("missing ACK for %s", id)
			}
			unique++
			repeats += v.calls - 1
		}
		if unique != (outage+recovery)*rate || repeats == 0 || n != 0 || size != 0 {
			t.Fatal(kind, unique, repeats, n, size)
		}
		acked := unique - flow.queued
		stable := "never"
		if flow.firstBelow != 0 {
			stable = flow.firstBelow.String()
		}
		online := (feeding - restored.Sub(started)).Seconds()
		t.Logf("kind=%s outage=%.3fs online=%.3fs proposed=%d accepted=%d input/s=%.2f stored=%d repeat=%d "+
			"lost=0 rejected=0 backlog=%d->%d->0 ack/s=%.2f slope=%.2f age_slope=%.3f first_at_most_300=%s drain=%v",
			kind, restored.Sub(started).Seconds(), online, unique, len(flow.latency), float64(unique)/feeding.Seconds(), unique, repeats,
			flow.backlog, flow.queued, float64(acked)/online, float64(flow.queued-flow.backlog)/online, (flow.age-flow.backlogAge).Seconds()/online, stable, drain)
		recoveryLatency(t, "append "+kind, flow.latency)
		if !testing.Short() && flow.queued >= flow.backlog {
			t.Errorf("%s backlog failed to shrink with continuous input", kind)
		}
	}
	var pages, free, pageSize int
	var pending int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM attempts)+(SELECT count(*) FROM queue)+(SELECT count(*) FROM rejected)").Scan(&pending); err != nil || pending != 0 {
		t.Fatal("unexpected residual rows", pending, err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT page_count,freelist_count,page_size FROM pragma_page_count,pragma_freelist_count,pragma_page_size").Scan(&pages, &free, &pageSize); err != nil {
		t.Fatal(err)
	}
	var journals int64
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if fi, err := os.Stat(path + suffix); err == nil {
			journals += fi.Size()
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	t.Logf("idle pages=%d free=%d file=%d sidecars=%d", pages, free, pages*pageSize, journals)
}

func recoveryDepth(t *testing.T, db *sql.DB, kind string) (int, int64, string) {
	t.Helper()
	var count, seq int
	var size int64
	var first string
	// SQLite returns id from the row that supplied the unique minimum seq.
	err := db.QueryRowContext(t.Context(), `SELECT count(*),coalesce(sum(length(payload)),0),coalesce(min(seq),0),coalesce(id,'') FROM queue WHERE kind=?`, kind).Scan(&count, &size, &seq, &first)
	if err != nil {
		t.Fatal(err)
	}
	return count, size, first
}

func recoveryLatency(t *testing.T, name string, samples []time.Duration) {
	t.Helper()
	if len(samples) == 0 {
		t.Fatal("no samples", name)
	}
	slices.Sort(samples)
	p := func(percent int) time.Duration { return samples[(len(samples)*percent-1)/100] }
	t.Logf("%s n=%d p50=%v p95=%v p99=%v", name, len(samples), p(50), p(95), p(99))
}

func pollRecoveryStatus(t *testing.T, store *outbox.Store, updates chan<- outbox.Status) func() {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st, err := store.Status(r.Context())
		if err != nil {
			http.Error(w, err.Error(), 503)
			return
		}
		if err := json.NewEncoder(w).Encode(st); err != nil {
			t.Error(err)
		}
	}))
	client := srv.Client()
	client.Timeout = 3 * time.Second
	const period = 50 * time.Millisecond
	done := make(chan struct{})
	var wg sync.WaitGroup
	var samples [2][]time.Duration
	var missed [2]int
	first := time.Now()
	for i := range samples {
		wg.Go(func() {
			next := first.Add(time.Duration(i) * period / 2)
			for {
				select {
				case <-done:
					return
				case <-time.After(time.Until(next)):
				}
				start := time.Now()
				res, err := client.Get(srv.URL + "/status")
				if err != nil {
					t.Error(err)
					return
				}
				var st outbox.Status
				err = errors.Join(json.NewDecoder(res.Body).Decode(&st), res.Body.Close())
				if err != nil || res.StatusCode != 200 || st.LogBytes < 0 || st.MetricBytes < 0 || st.LogBytes+st.MetricBytes != st.Bytes {
					t.Error(st, err)
					return
				}
				samples[i] = append(samples[i], time.Since(start))
				select {
				case updates <- st:
				default:
				}
				skipped := int(time.Since(next) / period)
				missed[i] += skipped
				next = next.Add(time.Duration(1+skipped) * period)
			}
		})
	}
	return sync.OnceFunc(func() {
		close(done)
		wg.Wait()
		srv.Close()
		t.Log("HTTP missed", missed)
		recoveryLatency(t, "HTTP", append(samples[0], samples[1]...))
	})
}
