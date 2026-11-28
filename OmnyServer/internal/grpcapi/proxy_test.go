package grpcapi

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

type sampleStore struct {
	store.Store
	calls   int
	offline bool
}

func (s *sampleStore) CommitSamples(ctx context.Context, values []store.Sample) ([]store.Outcome, error) {
	s.calls++
	if s.offline {
		return nil, errors.New("database unavailable")
	}
	out := make([]store.Outcome, len(values))
	for i, v := range values {
		r := protocol.SampleResult{SampleID: v.ID, Status: "stored"}
		if v.Reason != "" {
			r.Status, r.Reason = "rejected", v.Reason
		}
		out[i].SampleResult = r
	}
	return out, nil
}

type testStream struct {
	grpc.ServerStream
	ctx    context.Context
	frames []*pb.ProxyData
	ack    *pb.SendDataResponse
}

func (s *testStream) Context() context.Context { return s.ctx }
func (s *testStream) Recv() (*pb.ProxyData, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	d := s.frames[0]
	s.frames = s.frames[1:]
	return d, nil
}

func (s *testStream) SendAndClose(r *pb.SendDataResponse) error { s.ack = r; return nil }

func TestSendData(t *testing.T) {
	c := cache.New()
	c.AddHost(model.Host{HostID: 1, Name: "vm"})
	c.AddItem(model.Item{ItemID: 2, HostID: 1, Key: "cpu"})
	db := new(sampleStore)
	server := NewProxyServer(c, history.NewWriter(db, zerolog.Nop()))
	if _, err := server.GetConfig(t.Context(), nil); status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	send := func(frames ...*pb.ProxyData) (*pb.SendDataResponse, error) {
		s := &testStream{ctx: t.Context(), frames: frames}
		err := server.SendData(s)
		return s.ack, err
	}
	value := &pb.ProxyValue{Itemid: 2, SampleId: "a", Value: "2"}
	one := &pb.ProxyData{BatchId: "batch", Hostid: 1, Values: []*pb.ProxyValue{value}}
	two := &pb.ProxyData{BatchId: "batch", Hostid: 3, Values: []*pb.ProxyValue{{Itemid: 2, SampleId: "b", Value: "3"}}}
	ack, err := send(one, two)
	if err != nil || ack.BatchId != "batch" || ack.Processed != 1 || ack.Failed != 1 || ack.Results[0].Status != pb.SampleResult_stored || ack.Results[1].Reason != "source_mismatch" {
		t.Fatalf("mixed ACK: %v %v", ack, err)
	}
	legacy := &pb.ProxyData{Host: "vm", Values: []*pb.ProxyValue{{Key: "cpu", Value: "4"}}}
	ack, err = send(legacy)
	if err != nil || !ack.Success || ack.Processed != 1 || len(ack.Results) != 0 {
		t.Fatalf("legacy: %v %v", ack, err)
	}
	calls := db.calls
	if _, err := send(one, legacy); status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
	if _, err := send(&pb.ProxyData{BatchId: "batch", Host: strings.Repeat("a", history.MaxBytes)}); status.Code(err) != codes.ResourceExhausted {
		t.Fatal(err)
	}
	if db.calls != calls {
		t.Fatal("committed malformed stream")
	}
	db.offline = true
	ack, err = send(one)
	if err != nil || ack.Processed != 0 || ack.Results[0].Status != pb.SampleResult_retry {
		t.Fatalf("DB outage: %v %v", ack, err)
	}
	ack, err = send(legacy)
	if err != nil || ack.Success || ack.Processed != 0 {
		t.Fatalf("legacy DB outage: %v %v", ack, err)
	}
}

func TestStreamRecordLimit(t *testing.T) {
	c := cache.New()
	c.AddHost(model.Host{HostID: 1, Name: "vm"})
	c.AddItem(model.Item{HostID: 1, ItemID: 2, Key: "cpu"})
	db := new(sampleStore)
	server := NewProxyServer(c, history.NewWriter(db, zerolog.Nop()))
	values := make([]*pb.ProxyValue, history.MaxSamples)
	for i := range values {
		values[i] = &pb.ProxyValue{Itemid: 2, SampleId: strconv.Itoa(i), Value: "2"}
	}
	frame := &pb.ProxyData{Hostid: 1, BatchId: "limit", Values: values}
	s := &testStream{ctx: t.Context(), frames: []*pb.ProxyData{frame}}
	if err := server.SendData(s); err != nil || s.ack.GetProcessed() != history.MaxSamples {
		t.Fatalf("boundary: %v %v", s.ack, err)
	}
	s = &testStream{ctx: t.Context(), frames: []*pb.ProxyData{frame, {Hostid: 1, BatchId: "limit", Values: values[:1]}}}
	if err := server.SendData(s); status.Code(err) != codes.ResourceExhausted || s.ack != nil || db.calls != 1 {
		t.Fatalf("over limit: %v %v, commits=%d", s.ack, err, db.calls)
	}
}
