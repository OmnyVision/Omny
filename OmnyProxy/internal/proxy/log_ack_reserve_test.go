package proxy

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
)

// One historical assignment is unavailable. The current assignment is healthy.
// The real spool stores and reopens every frame. Only the RPCs are simulated.
type partialLogReceiver struct{ *routeSender }

func (s partialLogReceiver) SendLogs(_ context.Context, _ string, batch string, entries []model.Entry) (*pb.SendDataResponse, error) {
	ack := routeAck(batch, entries)
	for i, e := range entries {
		if e.HostID == 2 {
			ack.Results[i].Status = pb.SampleResult_retry
			ack.Results[i].Reason = "assignment_unavailable"
		}
	}
	return ack, nil
}

// From OmnyProxy run go test -race -v -count=1 -run '^TestLogACKKeepsMetricReserve$' ./internal/proxy
func TestLogACKKeepsMetricReserve(t *testing.T) {
	for _, tc := range []struct {
		name        string
		metricBytes int
		sampleID    func(int) string
	}{
		{"uuid_small", 1, func(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", i) }},
		{"uuid_text64KiB", 64 << 10, func(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", i) }},
		{"escaped_small", 1, func(i int) string { return strings.Repeat("a&", 60) + fmt.Sprintf("%08d", i) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, snapshot, _ := routeProxy(t, "logs.test:9090")
			cfg := original.cfg
			original.Close()
			cfg.Spool.MaxSizeMB = 1
			reopen := func() *Proxy {
				t.Helper()
				p, err := New(cfg, original.log)
				if err != nil {
					t.Fatal(err)
				}
				p.sender = partialLogReceiver{&routeSender{serverClient: p.sender}}
				return p
			}
			p := reopen()
			defer func() { p.Close() }()
			pending := 0
			for i := 0; ; i++ {
				id := tc.sampleID(i)
				if !protocol.ValidSampleID(id) {
					t.Fatal("invalid fixture ID", id)
				}
				host, hostID, version := "vm", uint64(1), snapshot.ConfigId
				if i%256 == 0 {
					host, hostID, version = "previous", 2, "1122334455667788"
				}
				line := protocol.LogEntry{Host: host, SampleID: id, Source: "app", Clock: time.Now().Unix(), Message: "record"}
				e := model.Entry{Host: host, HostID: hostID, ConfigID: version, Value: model.Value{SampleID: id}, Log: &line}
				if err := p.spool.Append(e); err != nil {
					if !strings.Contains(err.Error(), "quota") {
						t.Fatal(err)
					}
					break
				}
				if hostID == 2 {
					pending++
				}
			}
			before := p.spool.Stats()
			t.Logf("before %+v", before)
			if pending == 0 || before.Queue <= pending {
				t.Fatal("fixture did not exercise both assignments")
			}
			if err := p.flush(t.Context()); err == nil {
				t.Fatal("expected incomplete historical ACK")
			}
			probe := func(stage string) {
				t.Helper()
				st := p.spool.Stats()
				t.Logf("%s %+v", stage, st)
				if st.Queue != pending || st.Rejected != 0 {
					t.Fatal("unexpected pending logs", st)
				}
				if err := p.spool.Writable(); err != nil {
					t.Errorf("%s Writable: %v", stage, err)
				}
				e := model.Entry{Host: "vm", HostID: 1, ConfigID: snapshot.ConfigId, Value: model.Value{SampleID: stage, Key: "text", ItemID: 2, Clock: time.Now().Unix(), Value: strings.Repeat("7", tc.metricBytes)}}
				if err := p.spool.Append(e); err != nil {
					t.Errorf("%s Append: %v", stage, err)
					return
				}
				// An incomplete ACK for historical logs may still be reported after a restart.
				err := p.flush(t.Context())
				sent := p.sender.(partialLogReceiver).metrics
				if len(sent) != 1 || sent[0].Value.SampleID != stage || p.spool.Stats().Queue != pending {
					t.Fatalf("probe not delivered: %v, stats %+v", err, p.spool.Stats())
				}
			}
			probe("after-ack")
			p.Close()
			p = reopen()
			probe("after-restart")
		})
	}
}
