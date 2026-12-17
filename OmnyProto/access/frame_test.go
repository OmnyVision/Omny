package access

import (
	"bytes"
	"io"
	"testing"

	"google.golang.org/protobuf/proto"
	pb "omny.dev/proto/logs/v1"
)

func TestAccessSnapshotPageIntegrity(t *testing.T) {
	for _, n := range []int{0, 1, 256, 257} {
		h := &pb.AccessHeader{Schema: 1, Installation: "one", Epoch: 1, Revision: int64(n), IssuedMs: 10000, ExpiresMs: 70000, Challenge: make([]byte, 32), PolicyHash: make([]byte, 32)}
		b := new(Builder)
		for i := 1; i <= n; i++ {
			if err := b.Add(&pb.AccessRow{Hostid: int64(i), Revision: int64(i), Deleted: true, Name: "old"}); err != nil {
				t.Fatal(err)
			}
		}
		frames, err := b.Build(1, h)
		if err != nil || len(frames) != 2+(n+255)/256 {
			t.Fatal(err)
		}
		check := func(f []*pb.AccessFrame, end error, want bool) {
			t.Helper()
			_, e := Receive(func() (*pb.AccessFrame, error) {
				if len(f) == 0 {
					return nil, end
				}
				x := f[0]
				f = f[1:]
				return x, nil
			}, h.Challenge, func(*pb.AccessFrame) error { return nil })
			if (e == nil) != want {
				t.Fatalf("n=%d err=%v", n, e)
			}
		}
		check(frames, io.EOF, true)
		check(frames, io.ErrUnexpectedEOF, false)
		check(frames[:len(frames)-1], io.EOF, false)
		if n == 257 {
			check([]*pb.AccessFrame{frames[0], frames[2], frames[3]}, io.EOF, false)
			check([]*pb.AccessFrame{frames[0], frames[1], frames[1], frames[2], frames[3]}, io.EOF, false)
			for _, mutate := range []func([]*pb.AccessFrame){
				func(f []*pb.AccessFrame) { f[2].Generation++ }, func(f []*pb.AccessFrame) { f[3].Seal.Counts = f[3].Seal.Counts[:5] }, func(f []*pb.AccessFrame) { f[3].Seal.Digest[0]++ }, func(f []*pb.AccessFrame) { f[1].Rows[0].Name = "changed" },
			} {
				f := make([]*pb.AccessFrame, len(frames))
				for i, x := range frames {
					f[i] = proto.Clone(x).(*pb.AccessFrame)
				}
				mutate(f)
				check(f, io.EOF, false)
			}
		}
	}
	if new(Builder).Add(&pb.AccessRow{Name: string(bytes.Repeat([]byte("x"), PageBytes))}) == nil {
		t.Fatal("oversize")
	}
}

func BenchmarkSnapshot(b *testing.B) {
	h := &pb.AccessHeader{Schema: 1, Installation: "one", Epoch: 1, IssuedMs: 10000, ExpiresMs: 70000, Challenge: make([]byte, 32), PolicyHash: make([]byte, 32)}
	b.ReportAllocs()
	for range b.N {
		var builder Builder
		for i := 1; i <= 10000; i++ {
			if err := builder.Add(&pb.AccessRow{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: int64(i), ConfigId: "C1"}); err != nil {
				b.Fatal(err)
			}
		}
		frames, e := builder.Build(1, h)
		if e != nil {
			b.Fatal(e)
		}
		_, e = Receive(func() (*pb.AccessFrame, error) {
			if len(frames) == 0 {
				return nil, io.EOF
			}
			f := frames[0]
			frames = frames[1:]
			return f, nil
		}, h.Challenge, func(*pb.AccessFrame) error { return nil })
		if e != nil {
			b.Fatal(e)
		}
	}
}
