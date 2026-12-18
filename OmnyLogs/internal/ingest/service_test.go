package ingest

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"omny.dev/pkg/protocol"
	pb "omny.dev/proto/logs/v1"
)

type unavailableControl struct {
	pb.LogsControlClient
	code codes.Code
}

func (c unavailableControl) Resolve(context.Context, *pb.Source, ...grpc.CallOption) (*pb.Host, error) {
	return nil, status.Error(c.code, "resolve failed")
}

func TestSourceFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		want string
	}{
		{codes.Unauthenticated, "retry"},     // receiver's own stale service credential
		{codes.Unavailable, "retry"},         // missing snapshot or unavailable control
		{codes.PermissionDenied, "rejected"}, // unauthorised originating client
	} {
		s := Service{control: unavailableControl{code: tc.code}}
		a, err := s.write(t.Context(), &pb.Source{Name: "vm"}, "batch", []protocol.LogEntry{{SampleID: "id"}})
		if err != nil || len(a.Results) != 1 || a.Results[0].Status != tc.want {
			t.Fatalf("%v: %+v %v", tc.code, a, err)
		}
	}
}
func TestEnvelopeAndConflicts(t *testing.T) {
	a := protocol.LogEntry{SampleID: "id", Message: "a"}
	b := a
	b.Message = "b"
	rows, err := prepare("batch", "host", []protocol.LogEntry{a, a, b}, false)
	if err != nil || len(rows) != 1 || rows[0].result.Reason != "sample_id_conflict" {
		t.Fatal(rows, err)
	}
	for _, entries := range [][]protocol.LogEntry{nil, {a, {}}, make([]protocol.LogEntry, MaxRows+1)} {
		if _, err := prepare("batch", "host", entries, false); status.Code(err) != codes.InvalidArgument {
			t.Fatal("accepted malformed envelope")
		}
	}
}
