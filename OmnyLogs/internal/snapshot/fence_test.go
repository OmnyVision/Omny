package snapshot

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

// Only the wire is simulated. The callback runs immediately before the seal.
type fixtureStream struct {
	grpc.ServerStreamingClient[pb.AccessFrame]
	ctx        context.Context
	build      func([]byte) []*pb.AccessFrame
	frames     []*pb.AccessFrame
	beforeSeal func()
}

func (s *fixtureStream) Fetch(ctx context.Context, q *pb.AccessRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.AccessFrame], error) {
	now := time.Now()
	state := tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}}}}
	s.ctx = peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{State: state}})
	s.frames = s.build(q.Challenge)
	return s, nil
}
func (s *fixtureStream) Context() context.Context { return s.ctx }
func (s *fixtureStream) Recv() (*pb.AccessFrame, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	f := s.frames[0]
	s.frames = s.frames[1:]
	if f.Seal != nil && s.beforeSeal != nil {
		s.beforeSeal()
	}
	return f, nil
}

func TestAccessSnapshotTransferFence(t *testing.T) {
	a, b, exec := fixtureReaders(t)
	ctx := t.Context()
	start := time.Now().Truncate(time.Millisecond)
	state := func() string {
		t.Helper()
		var v string
		if err := a.db.QueryRow(ctx, "SELECT row_to_json(s)::text FROM logs_access s").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	send := func(r *Reader, gen, owner int64, origin, fp string, partial bool, hook func(), success bool) {
		t.Helper()
		stream := &fixtureStream{beforeSeal: hook, build: func(challenge []byte) []*pb.AccessFrame {
			epoch := int64(1)
			if fp == "B" {
				epoch = 2
			}
			frames := fixtureImage(t, gen, epoch, owner, origin, fp, start, challenge)
			if partial {
				return frames[:1]
			}
			return frames
		}}
		if err := r.Refresh(ctx, stream); (err == nil) != success {
			t.Fatalf("generation %d: %v", gen, err)
		}
	}
	check := func(r *Reader, fp string, want Category) {
		t.Helper()
		d := r.ResolveLocal(ctx, &pb.Source{Name: "vm", Fingerprint: fp}, Identity{fp, start.Add(time.Hour)})
		if d.Category != want || (r.LookupLocal(ctx, 1).Category == Known) != (want != Unknown) {
			t.Fatalf("want %s got %+v", want, d)
		}
	}
	exec("INSERT INTO logs_transfer_runs VALUES ('x','s','" + originX + "'),('y','s','" + originY + "')")
	initial := state()
	send(a, 99, 77, originY, "B", false, nil, false) // unfinished import
	exec("UPDATE logs_transfer_gate SET installed_run='x'")
	for _, partial := range []bool{true, false} {
		send(a, 9999, 77, originY, "B", partial, nil, false)
		if state() != initial {
			t.Fatal("foreign origin changed snapshot")
		}
	}
	send(a, 1, 77, originX, "A", false, nil, true)
	send(b, 2, 77, originX, "A", true, nil, false)
	check(a, "A", Known)
	if !a.active.Load().until.Equal(start.Add(access.TTL)) {
		t.Fatal("renewed incomplete lease")
	}
	send(b, 3, 88, originX, "A", true, nil, false)
	send(b, 4, 77, originX, "A", true, nil, false)
	check(a, "A", Unknown)
	send(b, 5, 77, originX, "A", false, nil, true)
	// The observer that reads between changes must stay fenced, too.
	send(a, 6, 88, originX, "A", true, nil, false)
	check(b, "A", Unknown)
	send(a, 7, 77, originX, "A", true, nil, false)
	check(b, "A", Unknown)
	send(a, 8, 77, originX, "A", false, nil, true)
	send(b, 9, 88, originX, "A", false, func() {
		send(b, 10, 77, originX, "A", false, nil, true)
	}, false)
	check(a, "A", Unknown)
	check(b, "A", Known)
	send(a, 11, 77, originX, "A", false, nil, true)
	pause := func() { exec("UPDATE logs_transfer_gate SET paused=true") }
	resume := func() { exec("UPDATE logs_transfer_gate SET paused=false") }
	send(b, 12, 77, originX, "A", false, func() {
		pause()
		// A never reads during this pause. Exercise B's real metrics callback.
		job, cancel := context.WithCancel(ctx)
		c := blockedClient{make(chan struct{})}
		done := make(chan struct{})
		go func() { defer close(done); b.Run(job, c) }()
		<-c.started
		var m struct{ Trusted bool }
		err := json.Unmarshal([]byte(stats.Get("lease").String()), &m)
		cancel()
		<-done
		if err != nil || m.Trusted {
			t.Fatal("metrics trusted during pause", err)
		}
		check(b, "A", Unknown)
		send(b, 13, 77, originX, "B", false, nil, false)
		resume()
	}, false)
	check(a, "A", Unknown)
	send(b, 14, 77, originX, "B", false, nil, true)
	check(b, "A", Denied)
	check(b, "B", Known)
	// A misses a second pause and the complete renewal of the same ACL.
	send(a, 15, 77, originX, "B", false, nil, true)
	pause()
	resume()
	send(b, 16, 77, originX, "B", false, nil, true)
	check(a, "B", Unknown)
	check(b, "B", Known)
	send(a, 17, 77, originX, "B", false, func() { exec("UPDATE logs_transfer_gate SET installed_run='y'") }, false)
	check(b, "B", Unknown)
	saved := state()
	send(b, 18, 77, originY, "B", false, nil, false)
	if state() != saved {
		t.Fatal("replaced existing origin")
	}
}
