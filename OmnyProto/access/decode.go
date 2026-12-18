package access

import (
	"bytes"
	"encoding/binary"
	"io"

	"google.golang.org/protobuf/proto"
	pb "omny.dev/proto/logs/v1"
)

// Decode validates a previously authenticated image. It cannot confer trust.
func Decode(data []byte) ([]*pb.AccessFrame, error) {
	if len(data) > MaxBytes {
		return nil, ErrLimit
	}
	rest := data
	next := func() (*pb.AccessFrame, error) {
		if len(rest) == 0 {
			return nil, io.EOF
		}
		if len(rest) < 4 {
			return nil, ErrInvalid
		}
		n := binary.BigEndian.Uint32(rest)
		rest = rest[4:]
		if n == 0 || n > PageBytes || n > uint32(len(rest)) {
			return nil, ErrInvalid
		}
		f := new(pb.AccessFrame)
		if err := proto.Unmarshal(rest[:n], f); err != nil {
			return nil, ErrInvalid
		}
		rest = rest[n:]
		return f, nil
	}
	first, err := next()
	if err != nil || first.Header == nil {
		return nil, ErrInvalid
	}
	rest = data
	frames, err := Receive(next, first.Header.Challenge, func(*pb.AccessFrame) error { return nil })
	if err != nil {
		return nil, err
	}
	encoded, err := Encode(frames)
	if err != nil || !bytes.Equal(encoded, data) {
		return nil, ErrInvalid
	}
	return frames, nil
}
