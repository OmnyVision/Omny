package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/config"
	"omny.dev/proxy/internal/model"
	"omny.dev/proxy/internal/sender"
)

type delayedServer struct {
	*sender.Sender
	sent    chan []model.Metric
	release chan struct{}
	calls   int
}

func (s *delayedServer) SendMetrics(ctx context.Context, id string, entries []model.Metric) (*pb.SendDataResponse, error) {
	s.calls++
	if s.calls > 1 {
		return nil, errors.New("link down")
	}
	s.sent <- entries
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.release:
	}
	return &pb.SendDataResponse{BatchId: id, Results: []*pb.SampleResult{{SampleId: "A", Status: pb.SampleResult_stored}, {SampleId: "B", Status: pb.SampleResult_stored}}}, nil
}

func TestAcceptDuringFlush(t *testing.T) {
	cfg := config.Default()
	cfg.Spool.Path = filepath.Join(t.TempDir(), "spool.dat")
	log := zerolog.Nop()
	p, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &pb.ProxyConfig{SupportsSampleResults: true, Hosts: []*pb.ProxyHost{{Hostid: 1, Name: "vm", Items: []*pb.ProxyItem{{Itemid: 2, Type: 7, Key: "cpu", Delay: "30"}}}}}
	b, _ := json.Marshal(snapshot.Hosts)
	hash := sha256.Sum256(b)
	snapshot.ConfigId = fmt.Sprintf("%x", hash[:8])
	if err := p.schedule.Apply(snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	accept := func(id string) {
		t.Helper()
		client, server := net.Pipe()
		defer client.Close()
		client.SetDeadline(time.Now().Add(2 * time.Second))
		go p.trapper.Handle(server)
		req := protocol.AgentDataRequest{BatchID: id, Request: "agent data", Host: "vm", Data: []protocol.AgentData{{SampleID: id, Clock: 20, Key: "cpu", Value: "1"}}}
		if err := json.NewEncoder(client).Encode(req); err != nil {
			t.Fatal(err)
		}
		var ack protocol.InfoResponse
		if err := json.NewDecoder(client).Decode(&ack); err != nil || len(ack.Results) != 1 || ack.Results[0].Status != "stored" {
			t.Fatal(ack, err)
		}
	}
	remote := &delayedServer{Sender: p.sender.(*sender.Sender), sent: make(chan []model.Metric, 1), release: make(chan struct{})}
	p.sender = remote
	accept("A")
	accept("B")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.flush(ctx) }()
	select {
	case entries := <-remote.sent:
		if len(entries) != 2 {
			t.Fatal(entries)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	accept("C")
	close(remote.release)
	if err := <-done; err == nil {
		t.Fatal("expected second delivery to fail")
	}
	p.Close()
	p, err = New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	pending, err := p.spool.NextUnseen(nil)
	if err != nil || pending == nil || len(pending.Entries) != 1 || pending.Entries[0].Value.SampleID != "C" {
		t.Fatal(pending, err)
	}
}

type routeSender struct {
	serverClient
	metrics, logs            []model.Entry
	logAddresses, logBatches []string
	logError                 func(context.Context) error
}

func (s *routeSender) SendMetrics(_ context.Context, id string, entries []model.Metric) (*pb.SendDataResponse, error) {
	start := len(s.metrics)
	for _, m := range entries {
		s.metrics = append(s.metrics, model.Entry{Host: m.Host, HostID: m.HostID, ConfigID: m.ConfigID, Value: m.Value})
	}
	return routeAck(id, s.metrics[start:]), nil
}

func (s *routeSender) SendLogs(ctx context.Context, address, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
	s.logs = append(s.logs, entries...)
	s.logAddresses = append(s.logAddresses, address)
	s.logBatches = append(s.logBatches, id)
	if s.logError != nil {
		return nil, s.logError(ctx)
	}
	return routeAck(id, entries), nil
}

func routeAck(id string, entries []model.Entry) *pb.SendDataResponse {
	ack := &pb.SendDataResponse{BatchId: id}
	for _, e := range entries {
		ack.Results = append(ack.Results, &pb.SampleResult{SampleId: e.Value.SampleID, Status: pb.SampleResult_stored})
	}
	return ack
}

func routeProxy(t *testing.T, address string) (*Proxy, *pb.ProxyConfig, *routeSender) {
	t.Helper()
	cfg := config.Default()
	cfg.Spool.Path = filepath.Join(t.TempDir(), "spool.dat")
	p, err := New(cfg, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	snapshot := &pb.ProxyConfig{LogsAddress: address, SupportsSampleResults: true,
		Hosts: []*pb.ProxyHost{{Hostid: 1, Name: "vm", AcceptsLogs: true}}}
	b, _ := json.Marshal(snapshot.Hosts)
	hash := sha256.Sum256(b)
	snapshot.ConfigId = fmt.Sprintf("%x", hash[:8])
	if err := p.schedule.Apply(snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	remote := &routeSender{serverClient: p.sender}
	p.sender = remote
	return p, snapshot, remote
}

func appendRouteEntry(t *testing.T, p *Proxy, configID, id string, log bool) {
	t.Helper()
	e := model.Entry{Host: "vm", HostID: 1, ConfigID: configID, Value: model.Value{SampleID: id, ItemID: 2, Key: "cpu", Clock: 20}}
	if log {
		e.Log = &protocol.LogEntry{Host: "vm", SampleID: id, Source: "app", Clock: 20, Severity: "INFO"}
	}
	if err := p.spool.Append(e); err != nil {
		t.Fatal(err)
	}
}

func TestFlushMixedWithoutLogsAddress(t *testing.T) {
	p, cfg, remote := routeProxy(t, "")
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	appendRouteEntry(t, p, cfg.ConfigId, "M1", false)
	appendRouteEntry(t, p, "historical", "L2", true)
	p = reopenMixed(t, p, remote)
	checkMixedDrain(t, p, remote)
}

func reopenMixed(t *testing.T, p *Proxy, remote *routeSender) *Proxy {
	t.Helper()
	p.Close()
	files, err := filepath.Glob(p.cfg.Spool.Path + ".segments/*.open")
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	logs, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files[0], append(logs, metrics...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(files[1]); err != nil {
		t.Fatal(err)
	}
	p, err = New(p.cfg, p.log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	remote.serverClient = p.sender
	p.sender = remote
	return p
}

func checkMixedDrain(t *testing.T, p *Proxy, remote *routeSender) {
	t.Helper()
	if st := p.spool.Stats(); st.Files != 1 || st.Queue != 3 {
		t.Fatal(st)
	}
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(remote.metrics) != 1 || remote.metrics[0].Value.SampleID != "M1" || len(remote.logs) != 0 {
		t.Fatal(remote.metrics, remote.logs)
	}
	pending, err := p.spool.NextUnseen(nil)
	if err != nil || pending == nil || len(pending.Entries) != 2 || pending.Entries[0].Value.SampleID != "L1" || pending.Entries[1].Value.SampleID != "L2" {
		t.Fatal(pending, err)
	}
}

func TestFlushLaterMetricsDuringLogOutage(t *testing.T) {
	for _, address := range []string{"", "logs.test:9090"} {
		t.Run(fmt.Sprintf("route=%t", address != ""), func(t *testing.T) {
			p, cfg, remote := routeProxy(t, address)
			remote.logError = func(context.Context) error { return errors.New("connection failed") }
			for i := 1; i <= 17; i++ {
				metric := i == 1 || i == 9 || i == 17
				appendRouteEntry(t, p, cfg.ConfigId, fmt.Sprint(i), !metric)
				// Seal this segment so each entry has its own segment.
				if b, err := p.spool.NextUnseen(nil); b == nil || err != nil {
					t.Fatal(b, err)
				}
			}
			// Start at the oldest segment; it follows the cursor at the newest one.
			for i, want := range []string{"1", "9", "17"} {
				err := p.flush(t.Context())
				if (err != nil) != (address != "" && i == 0) {
					t.Fatal(err)
				}
				if len(remote.metrics) != i+1 || remote.metrics[i].Value.SampleID != want {
					t.Fatal(remote.metrics)
				}
			}
			wantAttempts := 0
			if address != "" {
				wantAttempts = 1
			}
			if len(remote.logs) != wantAttempts {
				t.Fatal(len(remote.logs), wantAttempts)
			}
			if st := p.spool.Stats(); st.Queue != 14 || st.Files != 14 {
				t.Fatal(st)
			}
			cfg.LogsAddress = "restored.test:9090"
			if err := p.schedule.Apply(cfg, time.Now()); err != nil {
				t.Fatal(err)
			}
			remote.logError = nil
			for range 2 {
				if err := p.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if st := p.spool.Stats(); st.Queue != 0 {
				t.Fatal(st)
			}
		})
	}
}

func TestLogTimeoutDoesNotStopFollowingMetrics(t *testing.T) {
	p, cfg, remote := routeProxy(t, "logs.test:9090")
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	if _, err := p.spool.NextUnseen(nil); err != nil {
		t.Fatal(err)
	}
	appendRouteEntry(t, p, cfg.ConfigId, "M2", false)
	// End the setup with the cursor after M2 so flush starts at L1.
	if _, err := p.spool.NextUnseen(nil); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	remote.logError = func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), logAttemptTimeout+2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.flush(ctx) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if len(remote.metrics) != 1 || remote.metrics[0].Value.SampleID != "M2" {
		t.Fatal(remote.metrics)
	}
	appendRouteEntry(t, p, cfg.ConfigId, "M3", false)
	cfg.LogsAddress = ""
	if err := p.schedule.Apply(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(remote.metrics) != 2 || remote.metrics[0].Value.SampleID != "M2" || remote.metrics[1].Value.SampleID != "M3" || len(remote.logs) != 1 {
		t.Fatal(remote.metrics, remote.logs)
	}
	if st := p.spool.Stats(); st.Queue != 1 {
		t.Fatal(st)
	}
}

func TestFlushRouteRemovedAndRestored(t *testing.T) {
	p, cfg, remote := routeProxy(t, "logs.test:9090")
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	appendRouteEntry(t, p, cfg.ConfigId, "M1", false)
	cfg.LogsAddress = ""
	if err := p.schedule.Apply(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(remote.metrics) != 1 || remote.metrics[0].Value.SampleID != "M1" || len(remote.logs) != 0 {
		t.Fatal(remote.metrics, remote.logs)
	}
	p.Close()
	restarted, err := New(p.cfg, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { restarted.Close() }()
	remote = &routeSender{serverClient: restarted.sender}
	restarted.sender = remote
	if err := restarted.flush(t.Context()); err != nil || len(remote.metrics)+len(remote.logs) != 0 {
		t.Fatal(err, remote.metrics, remote.logs)
	}
	if st := restarted.spool.Stats(); st.Queue != 2 {
		t.Fatal(st)
	}
	historicalID := cfg.ConfigId
	cfg.Hosts = []*pb.ProxyHost{{Hostid: 2, Name: "vm", AcceptsLogs: true}}
	raw, _ := json.Marshal(cfg.Hosts)
	hash := sha256.Sum256(raw)
	cfg.ConfigId = fmt.Sprintf("%x", hash[:8])
	cfg.LogsAddress = "restored.test:9090"
	if err := restarted.schedule.Apply(cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if err := restarted.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(remote.logs) != i || remote.logs[i-1].Log.SampleID != "L1" || remote.logs[i-1].ConfigID != historicalID || remote.logs[i-1].HostID != 1 || remote.logAddresses[i-1] != cfg.LogsAddress {
			t.Fatal(remote.logs)
		}
		if i == 1 {
			if st := restarted.spool.Stats(); st.Queue != 1 {
				t.Fatal(st)
			}
			restarted.Close()
			reopened, err := New(p.cfg, zerolog.Nop())
			if err != nil {
				t.Fatal(err)
			}
			restarted = reopened
			remote.serverClient = reopened.sender
			reopened.sender = remote
		}
	}
	if remote.logBatches[0] == remote.logBatches[1] {
		t.Fatal("distinct offsets shared one batch ID")
	}
	if st := restarted.spool.Stats(); st.Queue != 0 {
		t.Fatal(st)
	}
}

func TestFlushCancelledDuringLogDelivery(t *testing.T) {
	p, cfg, remote := routeProxy(t, "logs.test:9090")
	appendRouteEntry(t, p, cfg.ConfigId, "L1", true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	remote.logError = func(context.Context) error {
		cancel()
		return ctx.Err()
	}
	if err := p.flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if st := p.spool.Stats(); st.Queue != 1 || len(remote.logs) != 1 {
		t.Fatal(st, remote.logs)
	}
}

type lostMetricACK struct{ *routeSender }

func (s lostMetricACK) SendMetrics(ctx context.Context, id string, entries []model.Metric) (*pb.SendDataResponse, error) {
	if _, err := s.routeSender.SendMetrics(ctx, id, entries); err != nil {
		return nil, err
	}
	return nil, errors.New("lost metric ACK")
}

func TestMixedSegmentSameID(t *testing.T) {
	for _, logsFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(logsFirst), func(t *testing.T) {
			p, cfg, remote := routeProxy(t, "")
			appendRouteEntry(t, p, cfg.ConfigId, "same", logsFirst)
			appendRouteEntry(t, p, cfg.ConfigId, "same", !logsFirst)
			p = reopenMixed(t, p, remote)
			p.sender = lostMetricACK{remote}
			if p.flush(t.Context()) == nil || len(remote.metrics) != 1 || p.spool.Stats().Queue != 2 {
				t.Fatal("missing metric dispatch or early removal")
			}
			p.sender = remote
			if err := p.flush(t.Context()); err != nil || len(remote.metrics) != 2 || len(remote.logs) != 0 || p.spool.Stats().Queue != 1 {
				t.Fatal(err, p.spool.Stats())
			}
			cfg.LogsAddress = "bad address"
			if p.schedule.Apply(cfg, time.Now()) == nil || p.schedule.LogsAddress() != "" {
				t.Fatal("accepted invalid route")
			}
			cfg.LogsAddress = "[::1]:9090"
			if err := p.schedule.Apply(cfg, time.Now()); err != nil {
				t.Fatal(err)
			}
			conflicts := 0
			p.sender = logSenderStub{remote, func(_ context.Context, addr, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
				if addr != cfg.LogsAddress || len(entries) != 1 || entries[0].Log == nil || entries[0].Value.SampleID != "same" {
					t.Fatal(entries)
				}
				conflicts++
				ack := routeAck(id, entries)
				ack.Results[0].Status = pb.SampleResult_rejected
				ack.Results[0].Reason = "sample_id_conflict"
				return ack, nil
			}}
			if err := p.flush(t.Context()); err != nil || conflicts != 1 || p.spool.Stats().Queue != 0 {
				t.Fatal(err, p.spool.Stats())
			}
		})
	}
}
