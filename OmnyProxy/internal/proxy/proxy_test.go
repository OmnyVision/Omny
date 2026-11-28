package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	sent    chan []model.Entry
	release chan struct{}
	calls   int
}

func (s *delayedServer) SendEntries(ctx context.Context, id string, entries []model.Entry) (*pb.SendDataResponse, error) {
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
	remote := &delayedServer{Sender: p.sender.(*sender.Sender), sent: make(chan []model.Entry, 1), release: make(chan struct{})}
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
	pending, err := p.spool.Next()
	if err != nil || pending == nil || len(pending.Entries) != 1 || pending.Entries[0].Value.SampleID != "C" {
		t.Fatal(pending, err)
	}
}
