// Package access defines the canonical, bounded snapshot wire format.
package access

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/proto"
	pb "omny.dev/proto/logs/v1"
)

const (
	CompactSchema   = 2
	CompactMetadata = "omny-grant-references"
	MaxSourceBytes  = 64 << 20
	PageBytes       = 256 << 10
	MaxBytes        = 16 << 20
	MaxRows         = 100000
	TTL             = 60 * time.Second
	Skew            = 2 * time.Second
)

var ErrInvalid = errors.New("invalid snapshot")
var ErrLimit = errors.New("snapshot capacity exceeded")

// PeerLimit also checks reused TLS connections, where the handshake can be old.
func PeerLimit(p *peer.Peer, now time.Time) (time.Time, error) {
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return time.Time{}, ErrInvalid
	}
	return ChainLimit(info.State, now)
}

func ChainLimit(state tls.ConnectionState, now time.Time) (time.Time, error) {
	if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return time.Time{}, ErrInvalid
	}
	limit := state.VerifiedChains[0][0].NotAfter
	for _, c := range state.VerifiedChains[0] {
		if now.Before(c.NotBefore) || !now.Before(c.NotAfter) {
			return time.Time{}, ErrInvalid
		}
		if c.NotAfter.Before(limit) {
			limit = c.NotAfter
		}
	}
	return limit, nil
}

type Builder struct {
	rows []*pb.AccessRow
	size int
}

func (b *Builder) Usage() (rows, bytes int) { return len(b.rows), b.size }

func (b *Builder) Add(r *pb.AccessRow) error {
	if r == nil || r.Kind < 0 || r.Kind > pb.AccessRow_GRANT || len(r.ProtoReflect().GetUnknown()) != 0 {
		return ErrInvalid
	}
	size := proto.Size(r) + 6
	if size > PageBytes-32 || b.size+size > MaxBytes || len(b.rows) >= MaxRows {
		return ErrLimit
	}
	b.size += size
	b.rows = append(b.rows, r)
	return nil
}

// Encode length-delimits deterministic frames for both hashing and storage.
func Encode(frames []*pb.AccessFrame) ([]byte, error) {
	var out []byte
	for _, f := range frames {
		n := proto.Size(f)
		if n > PageBytes || len(out)+4+n > MaxBytes {
			return nil, ErrLimit
		}
		out = binary.BigEndian.AppendUint32(out, uint32(n))
		var err error
		out, err = (proto.MarshalOptions{Deterministic: true}).MarshalAppend(out, f)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (b *Builder) Build(gen int64, h *pb.AccessHeader) ([]*pb.AccessFrame, error) {
	frames := []*pb.AccessFrame{{Generation: gen, Header: h}}
	counts := make([]uint32, 6)
	var page *pb.AccessFrame
	size := 0
	for _, r := range b.rows {
		n := proto.Size(r) + 6
		if page == nil || len(page.Rows) == 256 || size+n > PageBytes-32 {
			page = &pb.AccessFrame{Generation: gen, Number: uint32(len(frames))}
			frames = append(frames, page)
			size = 0
		}
		counts[r.Kind]++
		page.Rows = append(page.Rows, r)
		size += n
	}
	// Stable content identity excludes the lease, challenge and issuance order.
	content := []*pb.AccessFrame{{Header: &pb.AccessHeader{Schema: h.Schema, Installation: h.Installation, Epoch: h.Epoch, Revision: h.Revision, RestrictAgent: h.RestrictAgent, RestrictIngest: h.RestrictIngest, PolicyHash: h.PolicyHash}}}
	for _, p := range frames[1:] {
		content = append(content, &pb.AccessFrame{Rows: p.Rows})
	}
	data, err := Encode(content)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	h.ContentHash = sum[:]
	data, err = Encode(frames)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes-128 {
		return nil, ErrLimit
	}
	digest := sha256.Sum256(data)
	return append(frames, &pb.AccessFrame{Generation: gen, Number: uint32(len(frames)), Seal: &pb.AccessSeal{Counts: counts, Digest: digest[:]}}), nil
}

func Receive(recv func() (*pb.AccessFrame, error), challenge []byte, observe func(*pb.AccessFrame) error) ([]*pb.AccessFrame, error) {
	var frames []*pb.AccessFrame
	var b Builder
	total := 0
	for {
		f, err := recv()
		if err != nil {
			return nil, err
		}
		n := proto.Size(f)
		total += n + 4
		if n > PageBytes || total > MaxBytes || len(f.GetRows()) > 256 {
			return nil, ErrLimit
		}
		if f == nil || f.Generation <= 0 || int(f.Number) != len(frames) || len(f.ProtoReflect().GetUnknown()) != 0 {
			return nil, ErrInvalid
		}
		if len(frames) == 0 {
			h := f.Header
			if h == nil || (h.Schema != 1 && h.Schema != CompactSchema) || h.Epoch <= 0 || h.Revision < 0 || h.Installation == "" || len(h.PolicyHash) != 32 || len(h.ContentHash) != 32 || len(challenge) != 32 || !bytes.Equal(challenge, h.Challenge) || len(h.ProtoReflect().GetUnknown()) != 0 || f.Seal != nil || len(f.Rows) != 0 {
				return nil, ErrInvalid
			}
			if err = observe(f); err != nil {
				return nil, err
			}
		} else if f.Generation != frames[0].Generation || f.Header != nil {
			return nil, ErrInvalid
		} else if f.Seal != nil {
			frames = append(frames, f)
			expected, err := b.Build(f.Generation, proto.Clone(frames[0].Header).(*pb.AccessHeader))
			if err != nil || len(expected) != len(frames) {
				return nil, ErrInvalid
			}
			for i, x := range expected {
				if !proto.Equal(x, frames[i]) {
					return nil, ErrInvalid
				}
			}
			if _, err = recv(); err != io.EOF {
				if err != nil {
					return nil, err
				}
				return nil, ErrInvalid
			}
			return frames, nil
		} else {
			if len(f.Rows) == 0 {
				return nil, ErrInvalid
			}
			for _, r := range f.Rows {
				if err = b.Add(r); err != nil {
					return nil, err
				}
			}
		}
		frames = append(frames, f)
	}
}
