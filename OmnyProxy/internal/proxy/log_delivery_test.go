package proxy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
)

type reviewReceiver struct {
	*routeSender
	logs func(context.Context, string, string, []model.Entry) (*pb.SendDataResponse, error)
}

func (s reviewReceiver) SendLogs(ctx context.Context, address, batch string, entries []model.Entry) (*pb.SendDataResponse, error) {
	return s.logs(ctx, address, batch, entries)
}

func TestReview36RetryDoesNotStarveOtherAssignments(t *testing.T) {
	for _, omitted := range []bool{false, true} {
		t.Run(fmt.Sprint("omitted=", omitted), func(t *testing.T) {
			p, cfg, remote := routeProxy(t, "logs.test:9090")
			appendRouteEntry(t, p, "old", "L1", true)
			appendRouteEntry(t, p, "old", "L0", true)
			appendRouteEntry(t, p, cfg.ConfigId, "L2", true)
			appendRouteEntry(t, p, cfg.ConfigId, "M", false)
			e := model.Entry{Host: "other", HostID: 2, ConfigID: cfg.ConfigId, Value: model.Value{SampleID: "L3"},
				Log: &protocol.LogEntry{Host: "other", SampleID: "L3", Source: "app", Clock: 20}}
			if err := p.spool.Append(e); err != nil {
				t.Fatal(err)
			}
			old, healthy := 0, 0
			p.sender = reviewReceiver{remote, func(_ context.Context, address, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
				ack := routeAck(id, entries)
				if entries[0].ConfigID == "old" && address == "logs.test:9090" {
					old++
					if omitted {
						ack.Results = ack.Results[1:]
					} else {
						ack.Results[0].Status = pb.SampleResult_retry
						ack.Results[0].Reason = "assignment_unavailable"
					}
				} else {
					if address == "restored.test:9090" && (len(entries) != 1 || entries[0].Value.SampleID != "L1" || entries[0].ConfigID != "old") {
						t.Fatal("unexpected replay", entries)
					}
					healthy++
				}
				return ack, nil
			}}
			if err := p.flush(t.Context()); err == nil {
				t.Fatal("incomplete ACK was not reported")
			}
			if err := p.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if old != 1 || healthy != 2 || len(remote.metrics) != 1 || p.spool.Stats().Queue != 1 {
				t.Fatal(old, healthy, len(remote.metrics), p.spool.Stats())
			}
			if omitted {
				handler := p.sender
				p.Close()
				restarted, err := New(p.cfg, p.log)
				if err != nil {
					t.Fatal(err)
				}
				defer restarted.Close()
				remote.serverClient = restarted.sender
				restarted.sender = handler
				p = restarted
			}
			cfg.LogsAddress = "restored.test:9090"
			if err := p.schedule.Apply(cfg, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := p.flush(t.Context()); err != nil || p.spool.Stats().Queue != 0 || healthy != 3 {
				t.Fatal(healthy, p.spool.Stats(), err)
			}
		})
	}
}

func TestReview36MetricReserveIsReusable(t *testing.T) {
	p, cfg, _ := routeProxy(t, "")
	var remote *routeSender
	profile := p.cfg
	p.Close()
	profile.Spool.MaxSizeMB = 1
	reopen := func() {
		t.Helper()
		var err error
		p, err = New(profile, p.log)
		if err != nil {
			t.Fatal(err)
		}
		remote = &routeSender{serverClient: p.sender}
		p.sender = remote
	}
	reopen()
	defer func() { p.Close() }()
	for i := range 5 {
		id := fmt.Sprint("L", i)
		e := model.Entry{Host: "vm", HostID: 1, ConfigID: cfg.ConfigId, Value: model.Value{SampleID: id},
			Log: &protocol.LogEntry{Host: "vm", SampleID: id, Source: "app", Clock: 20, Message: strings.Repeat("x", 48000)}}
		if err := p.spool.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	for cycle := range 3 {
		count := 65
		if cycle == 0 {
			count = 90
		}
		for i := range count {
			e := model.Entry{Host: "vm", HostID: 1, ConfigID: cfg.ConfigId, Value: model.Value{SampleID: fmt.Sprintf("M%d-%d", cycle, i), ItemID: 2, Key: "cpu", Clock: 20, Value: strings.Repeat("2", 1000)}}
			if err := p.spool.Append(e); err != nil {
				t.Fatal(cycle, i, err)
			}
		}
		if err := p.flush(t.Context()); err != nil || len(remote.metrics) != count || p.spool.Stats().Queue != 5 {
			t.Fatal(len(remote.metrics), p.spool.Stats(), err)
		}
		if err := p.spool.Writable(); err != nil {
			t.Fatal(p.spool.Stats(), err)
		}
		appendRouteEntry(t, p, cfg.ConfigId, fmt.Sprint("probe", cycle), false)
		if err := p.flush(t.Context()); err != nil || len(remote.metrics) != count+1 {
			t.Fatal(len(remote.metrics), err)
		}
		p.Close()
		reopen()
	}
}

func TestReview36RecoveredDiskWithMissingRoute(t *testing.T) {
	p, cfg, remote := routeProxy(t, "")
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	b, err := p.spool.NextUnseen(nil)
	if err != nil || b == nil {
		t.Fatal(b, err)
	}
	path := filepath.Join(p.cfg.Spool.Path+".segments", fmt.Sprintf("%020d.ack", b.Segment))
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(t.Context()); err == nil || p.spool.Writable() == nil {
		t.Fatal("read fault did not block the spool")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.spool.Writable(); err != nil {
		t.Fatal(err)
	}
	appendRouteEntry(t, p, cfg.ConfigId, "M", false)
	if err := p.flush(t.Context()); err != nil || len(remote.metrics) != 1 || p.spool.Stats().Queue != 1 {
		t.Fatal(remote.metrics, p.spool.Stats(), err)
	}
}

func TestReview36MeasureMetricDelay(t *testing.T) {
	p, cfg, remote := routeProxy(t, "logs.test:9090")
	for i := range 10 {
		appendRouteEntry(t, p, fmt.Sprint("config", i), fmt.Sprint("L", i), true)
	}
	if _, err := p.spool.NextUnseen(nil); err != nil {
		t.Fatal(err)
	}
	appendRouteEntry(t, p, cfg.ConfigId, "M2", false)
	if _, err := p.spool.NextUnseen(nil); err != nil {
		t.Fatal(err)
	}
	var delay time.Duration
	p.sender = reviewReceiver{remote, func(_ context.Context, _ string, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
		if len(remote.metrics) == 0 {
			delay += 1500 * time.Millisecond
		}
		return routeAck(id, entries), nil
	}}
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("simulated Logs time before M2: %s", delay)
	if delay != 0 || len(remote.metrics) != 1 {
		t.Fatal(delay, remote.metrics)
	}
}

func TestLogPhaseBudgetResumesUnsentAssignments(t *testing.T) {
	p, cfg, remote := routeProxy(t, "logs.test:9090")
	for i := range 3 {
		appendRouteEntry(t, p, fmt.Sprint("config", i), fmt.Sprint("L", i), true)
	}
	if _, err := p.spool.NextUnseen(nil); err != nil {
		t.Fatal(err)
	}
	appendRouteEntry(t, p, cfg.ConfigId, "M2", false)
	var sent []string
	p.sender = reviewReceiver{remote, func(ctx context.Context, _, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
		if len(remote.metrics) != 1 {
			t.Fatal("log phase started before metrics were confirmed")
		}
		sent = append(sent, entries[0].Value.SampleID)
		timer := time.NewTimer(1200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			return routeAck(id, entries), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	started := time.Now()
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || time.Since(started) >= logFlushBudget+time.Second || p.spool.Stats().Queue != 1 {
		t.Fatal(sent, time.Since(started), p.spool.Stats())
	}
	if err := p.flush(t.Context()); err != nil || strings.Join(sent, ",") != "L0,L1,L2" || p.spool.Stats().Queue != 0 {
		t.Fatal(sent, p.spool.Stats(), err)
	}
}

func TestLogRetryPolicyScopesAndExpires(t *testing.T) {
	var retry logRetryPolicy
	key := logAssignment{host: "vm", id: 1, config: "old"}
	others := []logAssignment{{"vm", 1, "new"}, {"vm", 2, "old"}, {"other", 1, "old"}}
	now := time.Unix(100, 0)
	retry.useAddress("logs-a", now)
	retry.acknowledged(key, now, true)
	if retry.ready(key, now) || !retry.ready(key, now.Add(logRetryInterval)) {
		t.Fatal("incomplete ACK did not set a finite assignment delay")
	}
	for _, other := range others {
		if !retry.ready(other, now) {
			t.Fatal("unrelated assignment blocked", other)
		}
	}
	retry.transportFailed(now)
	if retry.ready(others[0], now) {
		t.Fatal("transport failure did not block the endpoint")
	}
	retry.useAddress("logs-b", now)
	if !retry.ready(key, now) || len(retry.assignments) != 0 {
		t.Fatal("previous endpoint delays leaked")
	}
	for i := range maxLogRetryAssignments + 2 {
		retry.acknowledged(logAssignment{"vm", uint64(i), "old"}, now, true)
	}
	if len(retry.assignments) != maxLogRetryAssignments {
		t.Fatal(len(retry.assignments))
	}
	retry.useAddress("logs-b", now.Add(logRetryInterval))
	if len(retry.assignments) != 0 {
		t.Fatal("expired assignments retained")
	}
}
