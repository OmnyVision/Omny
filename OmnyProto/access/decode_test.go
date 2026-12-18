package access

import (
	"bytes"
	"testing"

	pb "omny.dev/proto/logs/v1"
)

func FuzzDecode(f *testing.F) {
	b := new(Builder)
	frames, err := b.Build(1, &pb.AccessHeader{Schema: 1, Epoch: 1, Installation: "test", PolicyHash: make([]byte, 32), Challenge: make([]byte, 32)})
	if err != nil {
		f.Fatal(err)
	}
	good, err := Encode(frames)
	if err != nil {
		f.Fatal(err)
	}
	if _, err = Decode(good); err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	for _, bad := range [][]byte{nil, {255, 255, 255, 255}, good[:len(good)-1], append(bytes.Clone(good), 0)} {
		if _, err = Decode(bad); err == nil {
			f.Fatal("partial snapshot")
		}
		f.Add(bad)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		frames, err := Decode(data)
		if err == nil {
			encoded, err := Encode(frames)
			if err != nil || !bytes.Equal(encoded, data) {
				t.Fatal("noncanonical")
			}
		}
	})
}
