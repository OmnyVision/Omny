package sender

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proxy/internal/model"
)

type receiver struct {
	pb.UnimplementedProxyServiceServer
	frames chan *pb.ProxyData
}

func (r *receiver) SendData(s pb.ProxyService_SendDataServer) error {
	if err := s.SendHeader(metadata.Pairs("omny-proxy-assignment", "1")); err != nil {
		return err
	}
	d, err := s.Recv()
	if err != nil {
		return err
	}
	r.frames <- d
	if _, err = s.Recv(); err != io.EOF {
		return err
	}
	if d.BatchId == "timeout" {
		<-s.Context().Done()
		return s.Context().Err()
	}
	return s.SendAndClose(&pb.SendDataResponse{BatchId: d.BatchId, Results: []*pb.SampleResult{{SampleId: d.Values[0].SampleId, Status: pb.SampleResult_stored}}})
}

func TestFinalAckDeadlineAndAddress(t *testing.T) {
	l := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	r := &receiver{frames: make(chan *pb.ProxyData, 2)}
	pb.RegisterProxyServiceServer(server, r)
	go server.Serve(l)
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///proxy", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := &Sender{client: pb.NewProxyServiceClient(conn), timeout: time.Second}
	e := model.Entry{Host: "vm", HostID: 7, ConfigID: "v1", Value: model.Value{ItemID: 8, SampleID: "a", Key: "log", Clock: 12, NS: 345, Value: "hello", Severity: 2, LastLogSize: 11, Mtime: 77, Source: "source", Timestamp: 33, LogEventID: 22}}
	for _, batch := range []string{"timeout", "retry"} {
		ack, err := s.SendEntries(t.Context(), batch, []model.Entry{e})
		if batch == "timeout" {
			if status.Code(err) != codes.DeadlineExceeded {
				t.Fatal(err)
			}
		} else if err != nil || ack.GetResults()[0].SampleId != "a" {
			t.Fatal(ack, err)
		}
		if !proto.Equal(<-r.frames, e.Fragment(batch)) {
			t.Fatal("wire data changed")
		}
	}
}

func TestSendEntriesRejectsLogBeforeDial(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	var dials atomic.Int32
	conn, err := grpc.NewClient("passthrough:///proxy", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			dials.Add(1)
			return listener.DialContext(ctx)
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	server := grpc.NewServer()
	defer server.Stop()
	r := &receiver{frames: make(chan *pb.ProxyData, 4)}
	pb.RegisterProxyServiceServer(server, r)
	go server.Serve(listener)
	metric := model.Entry{Value: model.Value{SampleID: "metric"}}
	line := model.Entry{Log: &protocol.LogEntry{SampleID: "log", Message: "fixture"}}
	for _, batch := range [][]model.Entry{{line}, {metric, line}, {line, metric}} {
		fresh := New("unused", time.Second)
		if ack, err := fresh.SendEntries(t.Context(), "blocked", batch); err == nil || ack != nil || fresh.conn != nil {
			t.Fatal(ack, err, fresh.conn)
		}
		s := &Sender{client: pb.NewProxyServiceClient(conn), timeout: time.Second}
		if ack, err := s.SendEntries(t.Context(), "blocked", batch); err == nil || ack != nil {
			t.Fatal(ack, err)
		}
	}
	if dials.Load() != 0 || len(r.frames) != 0 {
		t.Fatal(dials.Load(), len(r.frames))
	}
	s := &Sender{client: pb.NewProxyServiceClient(conn), timeout: time.Second}
	ack, err := s.SendEntries(t.Context(), "metric", []model.Entry{metric})
	if err != nil || ack.GetBatchId() != "metric" {
		t.Fatal(ack, err)
	}
	if frame := <-r.frames; len(frame.Logs) != 0 || len(frame.Values) != 1 || frame.Values[0].SampleId != "metric" {
		t.Fatal(frame)
	}
}
