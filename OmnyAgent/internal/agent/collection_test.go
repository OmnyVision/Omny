//go:build cgo && (linux || darwin)

package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/outbox"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

type checkFunc func(context.Context, []string) (string, error)

func (checkFunc) Keys() []string { return []string{"probe"} }

func (f checkFunc) Execute(ctx context.Context, _ string, args []string) (string, error) {
	return f(ctx, args)
}

func planFor(keys ...string) protocol.ActiveChecksResponse {
	r := routeSchedule("")
	r.Data = nil
	for _, k := range keys {
		r.Data = append(r.Data, protocol.ActiveCheckItem{Key: k, Delay: "1"})
	}
	return r
}

func fixtureScheduler(t *testing.T, p plugin.Plugin, keys ...string) *Scheduler {
	t.Helper()
	q, closeQ := openQueue(t, ":memory:")
	t.Cleanup(closeQ)
	s := testScheduler(t, plugin.NewRegistry(p, plugin.NewAgentPlugin()), routeConfig(), zerolog.Nop(), q)
	checkSchedule(t, s, planFor(keys...), false)
	return s
}

func asyncPass(s *Scheduler, ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); s.collect(ctx) }()
	return done
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case x := <-ch:
		return x
	case <-time.After(2 * time.Second):
		t.Fatal("event timeout")
		panic("unreachable")
	}
}

func measurements(t *testing.T, s *Scheduler, want int, lost uint64) []protocol.AgentData {
	t.Helper()
	ctx := t.Context()
	rows, err := s.store.Pending(ctx, "agent data", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.store.Status(ctx)
	if err != nil || len(rows) != want || st.Lost != lost {
		t.Fatalf("rows=%d lost=%d err=%v", len(rows), st.Lost, err)
	}
	var data []protocol.AgentData
	for _, r := range rows {
		var m protocol.AgentData
		if json.Unmarshal(r.Payload, &m) != nil || m.SampleID == "" || m.SampleID != r.ID || m.Clock <= 0 {
			t.Fatal("invalid metric")
		}
		data = append(data, m)
	}
	return data
}

func TestIS7TimeoutConfig(t *testing.T) {
	for _, v := range []string{"", "0", "-1", "1", "3", "9223372036", "9223372037"} {
		if strconv.IntSize == 32 && len(v) > 9 {
			continue
		}
		path := filepath.Join(t.TempDir(), "agent.yaml")
		data := "ServerActive: server.test:10051\nHostname: vm\n"
		if v != "" {
			data += "Timeout: " + v + "\n"
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil || cfg.Validate() != nil {
			t.Fatal(v, err, cfg.Validate())
		}
		s, err := NewScheduler(plugin.NewRegistry(), cfg, zerolog.Nop(), nil)
		if v == "9223372037" {
			if err == nil || !strings.Contains(err.Error(), "Timeout") {
				t.Fatal(err)
			}
			continue
		}
		sec, _ := strconv.ParseInt(v, 10, 64)
		if sec <= 0 {
			sec = 3
		}
		if err != nil || s.checkTimeout != time.Duration(sec)*time.Second {
			t.Fatal(v, err)
		}
	}
}

func TestIS7PingBeforeDeadline(t *testing.T) {
	started := make(chan context.Context, 1)
	release := make(chan struct{}, 1)
	s := fixtureScheduler(t, checkFunc(func(ctx context.Context, _ []string) (string, error) { started <- ctx; <-release; return "done", nil }), "probe", "agent.ping")
	s.directAddress = logsA
	var logs, metrics int
	s.exchangeLogs = func(req, reply any) error { logs++; return stored(req, reply) }
	s.exchange = func(req, reply any) error {
		if req.(delivery).Request != "agent data" {
			return errors.New("misrouted log")
		}
		metrics++
		return stored(req, reply)
	}
	entry := queueLog(t, s)
	plan := planFor("probe", "agent.ping")
	plan.LogsAddress = "other.test:10052"
	checkSchedule(t, s, plan, true)
	done := asyncPass(s, t.Context())
	defer func() { close(release); receive(t, done) }()
	child := receive(t, started)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		rows, err := s.store.Pending(t.Context(), "agent data", 4096)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) > 0 {
			break
		}
		select {
		case <-child.Done():
			t.Fatal("ping blocked")
		case <-tick.C:
		}
	}
	m := measurements(t, s, 1, 0)[0]
	if m.Key != "agent.ping" || m.Value != "1" || child.Err() != nil {
		t.Fatal(m, child.Err())
	}
	sendBatch(t, s, "agent data")
	measurements(t, s, 0, 0)
	sendBatch(t, s, "log data")
	checkPendingLog(t, s, entry)
	if metrics != 1 || logs != 0 {
		t.Fatal(metrics, logs)
	}
	plan.LogsAddress = logsA
	checkSchedule(t, s, plan, true)
	sendBatch(t, s, "log data")
	if rows, err := s.store.Pending(t.Context(), "log data", 4096); err != nil || len(rows) != 0 || logs != 1 || child.Err() != nil {
		t.Fatal(rows, err, logs, child.Err())
	}
}

func TestIS7LateCallSurvivesRefresh(t *testing.T) {
	started := make(chan context.Context, 2)
	release := make(chan struct{}, 1)
	defer close(release)
	var count atomic.Int32
	s := fixtureScheduler(t, checkFunc(func(ctx context.Context, _ []string) (string, error) {
		started <- ctx
		if count.Add(1) == 1 {
			<-release
			return "late", nil
		}
		return "new", nil
	}), "probe[a]")
	s.checkTimeout = 100 * time.Millisecond
	s.collect(t.Context())
	receive(t, started)
	exited := s.busy["probe[a]"]
	for range 3 {
		checkSchedule(t, s, planFor(), true)
		checkSchedule(t, s, planFor("probe[a]"), true)
		s.collect(t.Context())
	}
	if count.Load() != 1 {
		t.Fatal("overlap")
	}
	measurements(t, s, 0, 1)
	release <- struct{}{}
	receive(t, exited)
	s.collect(t.Context())
	if m := measurements(t, s, 1, 1)[0]; m.Value != "new" || count.Load() != 2 {
		t.Fatal(m)
	}
}

func TestIS7PlanContinuity(t *testing.T) {
	for _, change := range []string{"same", "delay", "remove", "item"} {
		t.Run(change, func(t *testing.T) {
			started := make(chan struct{}, 4)
			gate := make(chan struct{}, activeWorkers)
			defer close(gate)
			s := fixtureScheduler(t, checkFunc(func(ctx context.Context, _ []string) (string, error) {
				started <- struct{}{}
				<-gate
				return "accepted", nil
			}), "probe")
			done := asyncPass(s, t.Context())
			receive(t, started)
			plan := planFor("probe")
			switch change {
			case "delay":
				plan.Data[0].Delay = "60"
			case "item":
				plan.Data[0].ItemID = 5
			case "remove":
				checkSchedule(t, s, planFor(), true)
			}
			checkSchedule(t, s, plan, true)
			gate <- struct{}{}
			receive(t, done)
			if change == "remove" || change == "item" {
				measurements(t, s, 0, 0)
			} else {
				s.collect(t.Context())
				measurements(t, s, 1, 0)
				if s.checks[0].lastSent.IsZero() || change == "delay" && s.checks[0].interval != time.Minute {
					t.Fatal("period reset")
				}
			}
		})
	}
}

func TestIS7BoundedAdmission(t *testing.T) {
	deadlines := make(chan time.Time, 10)
	started := make(chan string, 10)
	gate := make(chan struct{}, activeWorkers)
	defer close(gate)
	keys := []string{"probe[0]", "probe[1]", "probe[2]", "probe[3]", "probe[removed]", "probe[tail]"}
	s := fixtureScheduler(t, checkFunc(func(ctx context.Context, args []string) (string, error) {
		d, _ := ctx.Deadline()
		deadlines <- d
		started <- args[0]
		if args[0] != "tail" {
			<-gate
		}
		return args[0], nil
	}), keys...)
	s.checkTimeout = time.Second
	done := asyncPass(s, t.Context())
	for range activeWorkers {
		receive(t, started)
		if d := receive(t, deadlines); !d.After(time.Now()) || time.Until(d) > time.Second {
			t.Fatal(d)
		}
	}
	s.mu.Lock()
	waiting := s.checks[5].lastSent.IsZero()
	s.mu.Unlock()
	if !waiting || len(started) != 0 {
		t.Fatal("premature admission")
	}
	plan := planFor(append(keys[:4:4], keys[5])...)
	checkSchedule(t, s, plan, true)
	now := time.Now()
	gate <- struct{}{}
	if got := receive(t, started); got != "tail" {
		t.Fatal(got)
	}
	if d := receive(t, deadlines); d.Before(now.Add(time.Second)) {
		t.Fatal("budget included waiting")
	}
	for i := 1; i < activeWorkers; i++ {
		gate <- struct{}{}
	}
	receive(t, done)
	if s.checks[4].lastSent.Before(now) {
		t.Fatal("interval before admission")
	}
	measurements(t, s, 5, 0)
}

func TestIS7Outcomes(t *testing.T) {
	parent, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	d, _ := parent.Deadline()
	ctx, end := context.WithTimeout(parent, 3*time.Second)
	defer end()
	if got, _ := ctx.Deadline(); !got.Equal(d) || checkOutcome(parent, ctx, d, nil) != cancelled {
		t.Fatal(got)
	}
	if checkOutcome(t.Context(), ctx, d, nil) != timedOut || checkOutcome(t.Context(), ctx, d.Add(-1), nil) != accepted {
		t.Fatal("deadline boundary")
	}
	var log bytes.Buffer
	s := fixtureScheduler(t, checkFunc(func(ctx context.Context, args []string) (string, error) {
		got, _ := ctx.Deadline()
		if got.After(d) {
			return "", errors.New("deadline exceeded parent")
		}
		if args[0] == "empty" {
			return "", nil
		}
		if args[0] == "unsupported" {
			return "", plugin.ErrUnsupported
		}
		return "", errors.New("private")
	}), "probe[empty]", "probe[private]", "probe[unsupported]", "missing[secret]")
	s.log = zerolog.New(&log)
	s.collect(parent)
	s.collect(parent)
	if m := measurements(t, s, 1, 3)[0]; m.Key != "probe[empty]" || m.Value != "" {
		t.Fatal(m)
	}
	if strings.Contains(log.String(), "private") || strings.Contains(log.String(), "secret") || !strings.Contains(log.String(), `"unsupported":2`) {
		t.Fatal("unsafe or missing diagnostics")
	}
}

func TestIS7ScheduleLimits(t *testing.T) {
	s := fixtureScheduler(t, testPlugin{}, "agent.ping")
	plan := planFor()
	for i := range 10001 {
		plan.Data = append(plan.Data, protocol.ActiveCheckItem{Key: fmt.Sprintf("test.key[%d]", i), Delay: "1"})
	}
	for _, bad := range []protocol.ActiveChecksResponse{plan, planFor(""), planFor("x", "x"), {Data: []protocol.ActiveCheckItem{{Key: "x", Delay: "0"}}}} {
		if s.applyChecks(t.Context(), bad, true) == nil || len(s.checks) != 1 {
			t.Fatal("invalid replacement")
		}
	}
	plan.Data = plan.Data[:10000]
	checkSchedule(t, s, plan, true)
	if len(s.checks) != 10000 {
		t.Fatal("limit")
	}
	checkSchedule(t, s, planFor(), true)
	if len(s.checks) != 0 {
		t.Fatal("not empty")
	}
}

func TestIS7WriteRecovery(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q, err := outbox.Open(t.Context(), db, 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	s := testScheduler(t, plugin.NewRegistry(plugin.NewAgentPlugin()), routeConfig(), zerolog.Nop(), q)
	if err = q.Append(t.Context(), "agent data", "full", []byte(`"`+strings.Repeat("x", 4094)+`"`), nil, 0); err != nil {
		t.Fatal(err)
	}
	checkSchedule(t, s, planFor("agent.ping"), false)
	s.collect(t.Context())
	st, err := q.Status(t.Context())
	if err != nil || st.Lost != 1 {
		t.Fatal(st, err)
	}
	rows, err := q.Pending(t.Context(), "agent data", 8192)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	if err = q.Apply(t.Context(), "batch", rows, protocol.InfoResponse{Response: "success", BatchID: "batch", Results: []protocol.SampleResult{{SampleID: "full", Status: "stored"}}}); err != nil {
		t.Fatal(err)
	}
	checkSchedule(t, s, planFor(), false)
	checkSchedule(t, s, planFor("agent.ping"), false)
	s.collect(t.Context())
	measurements(t, s, 1, 1)
}

func TestIS7PartialMetricAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	s, finish := routeScheduler(t, path, routeConfig())
	checkSchedule(t, s, planFor("agent.ping", "agent.version"), true)
	s.collect(t.Context())
	rows := measurements(t, s, 2, 0)
	db := inspectQueue(t, path)
	retry := func(id string, want int) {
		t.Helper()
		var attempts int
		if err := db.QueryRow("SELECT n FROM attempts WHERE id=?", id).Scan(&attempts); err != nil || attempts != want {
			t.Fatal(attempts, err)
		}
		// Advance only this sample's retry time, leaving the attempt counter intact.
		if _, err := db.Exec("UPDATE attempts SET due=0 WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
	}
	lost := errors.New("lost ACK")
	s.exchange = func(req, reply any) error { return lost }
	if err := s.deliver(t.Context(), "agent data"); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	for _, m := range rows {
		retry(m.SampleID, 1)
	}
	for i, m := range measurements(t, s, 2, 0) {
		if m.SampleID != rows[i].SampleID {
			t.Fatal("ID changed on retry")
		}
	}
	s.exchange = func(req, reply any) error {
		d := req.(delivery)
		*reply.(*protocol.InfoResponse) = protocol.InfoResponse{Response: "success", BatchID: d.Batch, Results: []protocol.SampleResult{{SampleID: rows[0].SampleID, Status: "stored"}}}
		return nil
	}
	sendBatch(t, s, "agent data")
	finish()
	s, finish = routeScheduler(t, path, routeConfig())
	defer finish()
	if err := s.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(s.checks) != 2 {
		t.Fatal("schedule missing")
	}
	retry(rows[1].SampleID, 2)
	if got := measurements(t, s, 1, 0)[0]; got.SampleID != rows[1].SampleID {
		t.Fatal("ID changed")
	}
	s.exchange = stored
	sendBatch(t, s, "agent data")
	measurements(t, s, 0, 0)
}

func TestIS7SharedSlots(t *testing.T) {
	var count atomic.Int32
	first := make(chan struct{}, 1)
	rest := make(chan struct{})
	defer close(first)
	defer close(rest)
	var keys []string
	for i := range 9 {
		keys = append(keys, fmt.Sprintf("probe[%d]", i))
	}
	s := fixtureScheduler(t, checkFunc(func(ctx context.Context, args []string) (string, error) {
		count.Add(1)
		switch args[0] {
		case "0":
			<-first
		case "8":
			return "tail", nil
		default:
			<-rest
		}
		return "late", nil
	}), append(keys, "agent.ping")...)
	s.checkTimeout = 150 * time.Millisecond
	var log bytes.Buffer
	s.log = zerolog.New(&log)
	s.collect(t.Context())
	if count.Load() != 8 || !s.checks[8].lastSent.IsZero() || !strings.Contains(log.String(), `"saturated":1`) {
		t.Fatal(count.Load(), log.String())
	}
	if got := measurements(t, s, 1, 8)[0]; got.Key != "agent.ping" {
		t.Fatal(got)
	}
	l := NewListener(s.registry, routeConfig(), zerolog.Nop())
	if got := l.execute(t.Context(), "agent.ping"); got != "1" {
		t.Fatal(got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if got := l.execute(ctx, "probe[passive]"); !strings.HasPrefix(got, protocol.NotSupportedPrefix) || ctx.Err() == nil || count.Load() != 8 {
		t.Fatal(got)
	}
	first <- struct{}{}
	receive(t, s.busy[keys[0]])
	checkSchedule(t, s, planFor(keys[8]), true)
	s.collect(t.Context())
	if got := measurements(t, s, 2, 8)[1]; got.Value != "tail" || count.Load() != 9 {
		t.Fatal(got)
	}
}

func TestIS7QueueAcrossTicks(t *testing.T) {
	s := fixtureScheduler(t, testPlugin{})
	var keys []string
	for i := range 100 {
		keys = append(keys, fmt.Sprintf("probe[%d]", i))
	}
	plan := planFor(keys...)
	plan.Data[0].Delay = "1ns"
	plan.Data[99].Delay = "60"
	checkSchedule(t, s, plan, false)
	var stats collectionStats
	queue, _ := s.ready(nil, &stats)
	for i := range keys {
		if len(queue) != len(keys) || queue[0].key != keys[i] {
			t.Fatalf("position %d depth %d", i, len(queue))
		}
		queue, _ = s.ready(queue[1:], &stats)
	}
	if stats.pending != 9900 || stats.missed == 0 {
		t.Fatal(stats)
	}
	e := checkEntry{interval: time.Second, lastSent: time.Now()}
	if e.missedPeriods(e.lastSent.Add(3500*time.Millisecond)) != 2 || e.missedPeriods(e.lastSent.Add(3900*time.Millisecond)) != 0 {
		t.Fatal("missed period counted twice")
	}
}

func TestIS7StoreClosedBeforeRelease(t *testing.T) {
	q, closeQ := openQueue(t, ":memory:")
	closed := false
	defer func() {
		if !closed {
			closeQ()
		}
	}()
	started := make(chan struct{}, 1)
	gate := make(chan struct{}, 1)
	defer close(gate)
	p := checkFunc(func(context.Context, []string) (string, error) { started <- struct{}{}; <-gate; return "late", nil })
	s := testScheduler(t, plugin.NewRegistry(p), routeConfig(), zerolog.Nop(), q)
	plan := planFor("probe")
	checkSchedule(t, s, plan, true)
	s.exchange = func(req, reply any) error { *reply.(*protocol.ActiveChecksResponse) = plan; return nil }
	before, stop := context.WithCancel(t.Context())
	stop()
	s.collect(before)
	if len(started) != 0 || !s.checks[0].lastSent.IsZero() {
		t.Fatal("started after cancellation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	receive(t, started)
	cancel()
	receive(t, done)
	measurements(t, s, 0, 0)
	closeQ()
	closed = true
	gate <- struct{}{}
	receive(t, s.busy["probe"])
}

func TestIS7StorageUsesParent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	s, finish := routeScheduler(t, path, routeConfig())
	defer finish()
	children := make(chan context.Context, 1)
	s.registry = plugin.NewRegistry(checkFunc(func(ctx context.Context, _ []string) (string, error) {
		children <- ctx
		return "saved", nil
	}))
	checkSchedule(t, s, planFor("probe"), false)
	db := inspectQueue(t, path)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM attempts"); err != nil {
		t.Fatal(err)
	}
	done := asyncPass(s, t.Context())
	child := receive(t, children)
	receive(t, child.Done())
	if child.Err() != context.Canceled {
		t.Fatal(child.Err())
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	receive(t, done)
	if measurements(t, s, 1, 0)[0].Value != "saved" {
		t.Fatal("missing result")
	}
}
