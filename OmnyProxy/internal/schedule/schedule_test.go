package schedule

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	pb "omny.dev/proto/proxy/v1"
)

func version(hosts ...*pb.ProxyHost) *pb.ProxyConfig {
	b, _ := json.Marshal(hosts)
	h := sha256.Sum256(b)
	return &pb.ProxyConfig{ConfigId: fmt.Sprintf("%x", h[:8]), Hosts: hosts}
}

func TestScheduleAcrossVersionsAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot")
	s := New(path, "west")
	if _, ok := s.Active("vm"); ok {
		t.Fatal("cold")
	}
	item := &pb.ProxyItem{Itemid: 2, Key: "cpu", Delay: "2", Params: `{"agent_endpoint":"vm:10050"}`}
	cfg := version(&pb.ProxyHost{Hostid: 1, Name: "vm", Items: []*pb.ProxyItem{item, {Itemid: 3, Type: 7, Delay: "10", Key: "disk"}}})
	now := time.Now()
	if err := s.Apply(cfg, now); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		at := now.Add(time.Duration(i) * 2 * time.Second)
		due := s.Due(at, 8)
		if len(due) != 1 {
			t.Fatal(due)
		}
		if len(s.Due(at, 8)) != 0 {
			t.Fatal("overlap")
		}
		s.Done(2)
		if err := s.Apply(cfg, at); err != nil {
			t.Fatal(err)
		}
	}
	old := s.Due(now.Add(6*time.Second), 8)[0]
	item2 := &pb.ProxyItem{Itemid: 2, Key: "cpu", Delay: "5", Params: item.Params}
	updated := version(&pb.ProxyHost{Hostid: 1, Name: "vm", Items: []*pb.ProxyItem{item2}})
	if err := s.Apply(updated, now.Add(7*time.Second)); err != nil {
		t.Fatal(err)
	}
	s.Done(2)
	if old.Version != cfg.ConfigId || len(s.Due(now.Add(11*time.Second), 8)) != 0 || len(s.Due(now.Add(12*time.Second), 8)) != 1 {
		t.Fatal("incorrect reschedule")
	}
	restored := New(path, "west")
	if err := restored.Restore(); err != nil {
		t.Fatal(err)
	}
	if id, _ := restored.Status(); id != updated.ConfigId {
		t.Fatal(id)
	}
	if err := restored.Apply(&pb.ProxyConfig{ConfigId: "wrong"}, now); err == nil {
		t.Fatal("accepted corrupt config")
	}
	if len(restored.Due(now.Add(time.Second), 8)) != 1 {
		t.Fatal("lost last snapshot")
	}
	if err := restored.Apply(version(), now); err != nil {
		t.Fatal(err)
	}
	checks, ok := restored.Active("vm")
	if !ok || len(checks) != 0 {
		t.Fatal(checks)
	}
}

func TestLogHostRouteChangesWithSameDigest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot")
	s := New(path, "west")
	cfg := version(&pb.ProxyHost{Hostid: 42, Name: "vm", AcceptsLogs: true})
	cfg.SupportsSampleResults = true
	verify := func(s *Schedule, route bool) {
		t.Helper()
		if id, version, assigned, routed := s.LogHost("vm"); id != 42 || version != cfg.ConfigId || !assigned || routed != route {
			t.Fatal(id, version, assigned, routed)
		}
		if _, _, assigned, _ := s.LogHost("other"); assigned {
			t.Fatal("foreign host assigned")
		}
	}
	for _, addr := range []string{"logs.test:9090", "", "another.test:9090"} {
		cfg.LogsAddress = addr
		if err := s.Apply(cfg, time.Now()); err != nil {
			t.Fatal(err)
		}
		verify(s, addr != "")
		restored := New(path, "west")
		if err := restored.Restore(); err != nil {
			t.Fatal(err)
		}
		verify(restored, addr != "")
	}
}
