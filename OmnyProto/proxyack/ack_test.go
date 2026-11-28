package proxyack_test

import (
	"context"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	pb "omny.dev/proto/proxy/v1"
	"omny.dev/proto/proxyack"
)

func TestInvalidAcknowledgements(t *testing.T) {
	stored := &pb.SampleResult{SampleId: "a", Status: pb.SampleResult_stored}
	for name, response := range map[string]*pb.SendDataResponse{
		"missing response":  nil,
		"legacy statistics": {Success: true, Processed: 2, Total: 2},
		"wrong batch":       {BatchId: "other", Results: []*pb.SampleResult{stored}},
		"duplicate receipt": {BatchId: "batch", Results: []*pb.SampleResult{stored, stored}},
		"foreign sample":    {BatchId: "batch", Results: []*pb.SampleResult{stored, {SampleId: "c"}}},
		"unknown status":    {BatchId: "batch", Results: []*pb.SampleResult{stored, {SampleId: "b", Status: 42}}},
		"empty result":      {BatchId: "batch", Results: []*pb.SampleResult{stored, nil}},
		"missing reason":    {BatchId: "batch", Results: []*pb.SampleResult{stored, {SampleId: "b", Status: pb.SampleResult_rejected}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := proxyack.Validate("batch", []string{"a", "b"}, response)
			if err == nil || got != nil {
				t.Fatalf("partially accepted invalid response: %v, %v", got, err)
			}
		})
	}
}

func TestPartialAcknowledgement(t *testing.T) {
	resp := &pb.SendDataResponse{BatchId: "batch", Success: true, Total: 3, Processed: 3, Results: []*pb.SampleResult{
		{SampleId: "b"}, {SampleId: "a", Status: pb.SampleResult_stored},
	}}
	got, err := proxyack.Validate("batch", []string{"a", "b", "c"}, resp)
	if err != nil || got["a"].GetStatus() != pb.SampleResult_stored || got["b"].GetStatus() != pb.SampleResult_unspecified || got["c"] != nil {
		t.Fatalf("unexpected partial acknowledgement: %v, %v", got, err)
	}
}

// Тестовый приёмник с квитанциями и счётчиком записей истории.
type receiver struct {
	pb.UnimplementedProxyServiceServer
	detailed bool
	receipts map[string]*pb.ProxyValue
	history  []string
	dropNext bool
}

func (s *receiver) GetConfig(context.Context, *pb.ProxyConfigRequest) (*pb.ProxyConfig, error) {
	return &pb.ProxyConfig{SupportsSampleResults: s.detailed}, nil
}

func (s *receiver) store(v *pb.ProxyValue) *pb.SampleResult {
	r := &pb.SampleResult{SampleId: v.SampleId, Status: pb.SampleResult_stored}
	prior := s.receipts[v.SampleId]
	switch {
	case prior != nil:
		if !proto.Equal(prior, v) {
			r.Status, r.Reason = pb.SampleResult_rejected, "sample_id_conflict"
		}
	case v.Value == "busy":
		r.Status, r.Reason = pb.SampleResult_retry, "storage_unavailable"
	case v.Value == "invalid":
		r.Status, r.Reason = pb.SampleResult_rejected, "invalid_value_type"
	default:
		s.receipts[v.SampleId] = v
		s.history = append(s.history, v.SampleId)
	}
	return r
}

func (s *receiver) SendData(stream pb.ProxyService_SendDataServer) error {
	var parts []*pb.ProxyData
	for {
		part, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(parts) > 0 && part.BatchId != parts[0].BatchId {
			return status.Error(codes.InvalidArgument, "inconsistent batch ID")
		}
		parts = append(parts, part)
	}
	resp := &pb.SendDataResponse{Success: true}
	for _, part := range parts {
		for _, v := range part.Values {
			resp.Total++
			if !s.detailed || part.BatchId == "" {
				resp.Processed++
				continue
			}
			resp.BatchId = part.BatchId
			r := s.store(v)
			resp.Results = append(resp.Results, r)
			if r.Status == pb.SampleResult_stored {
				resp.Processed++
			} else {
				resp.Failed++
			}
		}
	}
	if s.dropNext {
		s.dropNext = false
		return status.Error(codes.Unavailable, "lost final response")
	}
	return stream.SendAndClose(resp)
}

func connect(t *testing.T, s *receiver) pb.ProxyServiceClient {
	t.Helper()
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	pb.RegisterProxyServiceServer(server, s)
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	dial := func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(dial))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return pb.NewProxyServiceClient(conn)
}

func exchange(t *testing.T, client pb.ProxyServiceClient, batch string, fragments ...[]*pb.ProxyValue) (*pb.SendDataResponse, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := client.SendData(ctx)
	if err != nil {
		return nil, err
	}
	for _, values := range fragments {
		if err := stream.Send(&pb.ProxyData{BatchId: batch, Values: values}); err != nil {
			return nil, err
		}
	}
	return stream.CloseAndRecv()
}

func TestStreamReceipts(t *testing.T) {
	s := &receiver{detailed: true, dropNext: true, receipts: make(map[string]*pb.ProxyValue)}
	client := connect(t, s)
	cfg, err := client.GetConfig(t.Context(), &pb.ProxyConfigRequest{})
	if err != nil || !cfg.GetSupportsSampleResults() {
		t.Fatalf("capability: %v, %v", cfg, err)
	}
	values := []*pb.ProxyValue{{SampleId: "a", Value: "12"}, {SampleId: "b", Value: "busy"}, {SampleId: "c", Value: "invalid"}}
	ids := []string{"a", "b", "c"}
	lost, err := exchange(t, client, "original", values[:1], values[1:])
	if status.Code(err) != codes.Unavailable || lost != nil {
		t.Fatalf("lost ACK: %v, %v", lost, err)
	}
	for _, batch := range []string{"original", "regrouped"} {
		parts := [][]*pb.ProxyValue{values[:1], values[1:]}
		if batch == "regrouped" {
			parts = [][]*pb.ProxyValue{values[:2], values[2:]}
		}
		ack, err := exchange(t, client, batch, parts...)
		if err != nil {
			t.Fatal(err)
		}
		got, err := proxyack.Validate(batch, ids, ack)
		if err != nil {
			t.Fatal(err)
		}
		expected := []*pb.SampleResult{
			{SampleId: "a", Status: pb.SampleResult_stored},
			{SampleId: "b", Status: pb.SampleResult_retry, Reason: "storage_unavailable"},
			{SampleId: "c", Status: pb.SampleResult_rejected, Reason: "invalid_value_type"},
		}
		for _, want := range expected {
			if !proto.Equal(got[want.SampleId], want) {
				t.Fatalf("sample %s: got %v, want %v", want.SampleId, got[want.SampleId], want)
			}
		}
		if ack.Processed != 1 || ack.Failed != 2 || ack.Total != 3 {
			t.Fatalf("legacy statistics: %v", ack)
		}
	}
	ack, err := exchange(t, client, "changed", []*pb.ProxyValue{{SampleId: "a", Value: "99"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := proxyack.Validate("changed", ids[:1], ack)
	if err != nil || got["a"].GetStatus() != pb.SampleResult_rejected || got["a"].GetReason() != "sample_id_conflict" || !reflect.DeepEqual(s.history, []string{"a"}) {
		t.Fatalf("conflict: %v, history %v, %v", got, s.history, err)
	}
}

func TestLegacyExchange(t *testing.T) {
	for _, detailed := range []bool{true, false} {
		client := connect(t, &receiver{detailed: detailed})
		cfg, err := client.GetConfig(t.Context(), &pb.ProxyConfigRequest{})
		if err != nil || cfg.GetSupportsSampleResults() != detailed {
			t.Fatalf("capability %v: %v", cfg, err)
		}
		ack, err := exchange(t, client, "", []*pb.ProxyValue{{Itemid: 1, Value: "12"}})
		if err != nil || !ack.GetSuccess() || ack.Processed != 1 || ack.Total != 1 || ack.Failed != 0 {
			t.Fatalf("legacy exchange: %v, %v", ack, err)
		}
		if !detailed {
			ack, err = exchange(t, client, "in-flight", []*pb.ProxyValue{{SampleId: "a", Value: "12"}})
			if err != nil {
				t.Fatal(err)
			}
			if result, err := proxyack.Validate("in-flight", []string{"a"}, ack); err == nil || result != nil {
				t.Fatalf("legacy server unexpectedly acknowledged sample: %v", result)
			}
		}
	}
}
