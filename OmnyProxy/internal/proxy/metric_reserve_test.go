package proxy

import (
	"fmt"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
	"omny.dev/proxy/internal/model"
)

// Run from OmnyProxy with go test -race -count=1 -run '^TestMetricReserveAfterLargeACKs$' -v ./internal/proxy
// Uses the IS-31 routeProxy fixture. No network or external storage required.
func TestMetricReserveAfterLargeACKs(t *testing.T) {
	original, snapshot, _ := routeProxy(t, "logs.test:9090")
	profile := original.cfg
	original.Close()
	profile.Spool.MaxSizeMB = 1
	reopen := func() (*Proxy, *routeSender) {
		t.Helper()
		p, err := New(profile, original.log)
		if err != nil {
			t.Fatal(err)
		}
		remote := &routeSender{serverClient: p.sender}
		p.sender = remote
		return p, remote
	}
	p, remote := reopen()
	defer func() { p.Close() }()
	entry := func(id string) model.Entry {
		return model.Entry{Host: "vm", HostID: 1, ConfigID: snapshot.ConfigId,
			Value: model.Value{SampleID: id, ItemID: 2, Key: "cpu", Clock: time.Now().Unix(), Value: "7"}}
	}
	// One pending log for every 255 metrics, starting with a fresh queue.
	const count = 845
	for i := range count {
		if i%255 == 0 {
			appendRouteEntry(t, p, snapshot.ConfigId, fmt.Sprint("L", i), true)
		}
		id := fmt.Sprintf("%0128d", i)
		if !protocol.ValidSampleID(id) {
			t.Fatal("invalid fixture ID", id)
		}
		if err := p.spool.Append(entry(id)); err != nil {
			t.Fatalf("metric %d: %v", i, err)
		}
	}
	snapshot.LogsAddress = ""
	if err := p.schedule.Apply(snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Logf("before ACK %+v", p.spool.Stats())
	for range 3 {
		if err := p.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(remote.metrics) != count || len(remote.logs) != 0 || p.spool.Stats().Queue != 4 {
		t.Fatalf("metrics %d logs %d stats %+v", len(remote.metrics), len(remote.logs), p.spool.Stats())
	}
	probe := func(stage string) {
		t.Helper()
		t.Logf("%s %+v", stage, p.spool.Stats())
		if err := p.spool.Writable(); err != nil {
			t.Errorf("%s Writable: %v", stage, err)
		}
		if err := p.spool.Append(entry("probe-" + stage)); err != nil {
			t.Errorf("%s Append: %v", stage, err)
			return
		}
		if err := p.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if p.spool.Stats().Queue != 4 {
			t.Fatal("probe stuck or pending log lost", p.spool.Stats())
		}
	}
	probe("after-ack")
	p.Close()
	p, _ = reopen()
	probe("after-restart")
}
