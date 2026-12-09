package grpcapi

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	pb "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/config"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
)

type snapshots map[string]*pb.ProxyConfig

func (m snapshots) SaveProxySnapshot(_ context.Context, id uint64, cfg *pb.ProxyConfig) error {
	m[fmt.Sprint(id, "/", cfg.ConfigId)] = cfg
	return nil
}

func (m snapshots) ProxySnapshot(_ context.Context, id uint64, v string) (*pb.ProxyConfig, error) {
	cfg, ok := m[fmt.Sprint(id, "/", v)]
	if !ok {
		return nil, errors.New("missing snapshot")
	}
	return cfg, nil
}

func (m snapshots) AgentEndpoints(context.Context, []int64) (map[uint64]string, error) {
	return map[uint64]string{1: "agent.lan:10055"}, nil
}

func (s *testStream) SendHeader(metadata.MD) error { return nil }
func TestAssignedHistory(t *testing.T) {
	c := cache.New()
	west, east := uint64(5), uint64(6)
	host := model.Host{HostID: 1, Name: "vm", ProxyID: &west}
	c.AddHost(host)
	c.AddItem(model.Item{ItemID: 3, HostID: 1, Key: "mem", Type: 7, Delay: "60"})
	c.AddItem(model.Item{ItemID: 4, HostID: 1, Key: "east", ProxyID: &east})
	c.AddItem(model.Item{ItemID: 2, HostID: 1, Key: "cpu", Delay: "30"})
	db := new(sampleStore)
	srv := NewProxyServer(c, history.NewWriter(db, zerolog.Nop()))
	cert := &x509.Certificate{Raw: []byte("verified identity")}
	sum := sha256.Sum256(cert.Raw)
	srv.SetBindings(map[string]config.ProxyBinding{fmt.Sprintf("%x", sum): {Name: "west", ID: west}}, snapshots{})
	ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}}})
	if _, err := srv.GetConfig(ctx, &pb.ProxyConfigRequest{Name: "east"}); status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	get := func() *pb.ProxyConfig {
		cfg, err := srv.GetConfig(ctx, &pb.ProxyConfigRequest{Name: "west", SupportsLogs: true})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := get()
	if len(cfg.Hosts) != 1 || len(cfg.Hosts[0].Items) != 2 || cfg.Hosts[0].Items[0].Itemid != 2 || cfg.ConfigId != get().ConfigId || !cfg.SupportsSampleResults {
		t.Fatal(cfg)
	}
	host.ProxyID = &east
	host.Name = "renamed"
	c.AddHost(host)
	if len(get().Hosts) != 0 {
		t.Fatal("revocation")
	}
	makeFrame := func(id, version, key string) *pb.ProxyData {
		return &pb.ProxyData{BatchId: "batch", ConfigId: version, Host: "vm", Hostid: 1, Values: []*pb.ProxyValue{{Itemid: 2, Key: key, SampleId: id, Clock: 10, Value: "1"}}}
	}
	s := &testStream{ctx: ctx, frames: []*pb.ProxyData{makeFrame("old", cfg.ConfigId, "cpu"), makeFrame("wrong", cfg.ConfigId, "replacement"), makeFrame("unknown", "unknown", "cpu")}}
	if err := srv.SendData(s); err != nil {
		t.Fatal(err)
	}
	r := s.ack.Results
	if len(r) != 3 || r[0].Status != pb.SampleResult_stored || r[1].Status != pb.SampleResult_rejected || r[2].Status != pb.SampleResult_retry {
		t.Fatal(s.ack)
	}
	logFrame := &pb.ProxyData{BatchId: "l", Host: "vm", Hostid: 1, ConfigId: cfg.ConfigId, Logs: []*pb.ProxyLog{{SampleId: "line", Clock: 10, Source: "auth", Message: "logged"}}}
	logs := &testStream{ctx: ctx, frames: []*pb.ProxyData{logFrame}}
	if err := srv.SendData(logs); status.Code(err) != codes.FailedPrecondition || logs.ack != nil {
		t.Fatal(err, logs.ack)
	}
}
