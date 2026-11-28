package grpcapi

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/store"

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
	if err := srv.SendData(logs); err != nil || len(logs.ack.GetResults()) != 1 || logs.ack.Results[0].Status != pb.SampleResult_stored {
		t.Fatal(err, logs.ack)
	}
	logFrame.Hostid = 2
	logs = &testStream{ctx: ctx, frames: []*pb.ProxyData{logFrame}}
	if err := srv.SendData(logs); err != nil || logs.ack.Results[0].Status != pb.SampleResult_rejected {
		t.Fatal(err, logs.ack)
	}

}

// Verify vm_logs receipts across direct and proxied retries using the migrated test database.
func TestVMLogReceiptAcrossRoutes(t *testing.T) {
	dsn := os.Getenv("OMNY_INGEST_TEST_DSN")
	if dsn == "" {
		t.Skip("requires test TimescaleDB")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	pg, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	proxyID := uint64(time.Now().UnixNano())
	name := fmt.Sprintf("agt-log-%d", proxyID)
	var host uint64
	if err = db.QueryRow(ctx, "INSERT INTO hosts(name) VALUES($1) RETURNING hostid", name).Scan(&host); err != nil {
		t.Fatal(err)
	}
	c := cache.New()
	c.AddHost(model.Host{HostID: host, Name: name, ProxyID: &proxyID})
	w := history.NewWriter(pg, zerolog.Nop())
	srv := NewProxyServer(c, w)
	cert := &x509.Certificate{Raw: []byte("test-proxy")}
	hash := sha256.Sum256(cert.Raw)
	srv.SetBindings(map[string]config.ProxyBinding{fmt.Sprintf("%x", hash): {ID: proxyID, Name: "west"}}, pg)
	ctx = peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}}})
	cfg, err := srv.GetConfig(ctx, &pb.ProxyConfigRequest{Name: "west", SupportsLogs: true})
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < 1500; offset += 250 {
		var samples []store.Sample
		frame := &pb.ProxyData{Host: name, Hostid: host, ConfigId: cfg.ConfigId, BatchId: fmt.Sprintf("batch-%d", offset)}
		for i := offset; i < offset+250; i++ {
			id := fmt.Sprintf("%s-%d", name, i)
			l := protocol.LogEntry{SampleID: id, Host: name, Source: "syslog", Message: fmt.Sprintf("marker-%d", i), Clock: time.Now().Unix(), Severity: "INFO"}
			samples = append(samples, history.VMLog(c, name, l))
			frame.Logs = append(frame.Logs, &pb.ProxyLog{SampleId: id, Message: l.Message, Clock: l.Clock, Source: l.Source, Severity: l.Severity})
		}
		direct := func() {
			ack, err := w.Write(ctx, frame.BatchId, samples)
			if err != nil || len(ack.Results) != len(samples) {
				t.Fatal(err, ack)
			}
			for _, r := range ack.Results {
				if r.Status != "stored" {
					t.Fatal(r)
				}
			}
		}
		proxied := func() {
			st := &testStream{ctx: ctx, frames: []*pb.ProxyData{frame}}
			if err := srv.SendData(st); err != nil {
				t.Fatal(err)
			}
			if len(st.ack.Results) != len(samples) {
				t.Fatal(st.ack)
			}
			for _, r := range st.ack.Results {
				if r.Status != pb.SampleResult_stored {
					t.Fatal(r)
				}
			}
		}
		if offset%500 == 0 {
			direct()
			proxied()
		} else {
			proxied()
			direct()
		}
	}
	var total, ids, markers int
	if err = db.QueryRow(ctx, "SELECT count(*),count(distinct sample_id),count(distinct message) FROM vm_logs WHERE hostid=$1", host).Scan(&total, &ids, &markers); err != nil || total != 1500 || ids != 1500 || markers != 1500 {
		t.Fatal(total, ids, markers, err)
	}
}
