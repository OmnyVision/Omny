package logtail

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"testing"

	"omny.dev/agent/internal/outbox"
)

type failedRead struct {
	*os.File
	err error
}

func (f failedRead) ReadAt([]byte, int64) (int, error) { return 0, f.err }

func TestIS8RawWindow(t *testing.T) {
	var w window
	var raw []byte
	for _, part := range []string{"", "é", "\r", "\n", strings.Repeat("x", 127), "y", strings.Repeat("a", 128), strings.Repeat("b", 129), strings.Repeat("c", 8192), "end"} {
		raw = append(raw, part...)
		w.add([]byte(part))
		if w.digest() != sha256.Sum256(raw[max(0, len(raw)-outbox.WindowSize):]) {
			t.Fatal(len(raw))
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw[0] ^= 1
	if _, err = f.Write(raw); err != nil {
		t.Fatal(err)
	}
	end := int64(len(raw))
	if ok, err := w.matches(f, end); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = f.WriteAt([]byte("!"), end-1); err != nil {
		t.Fatal(err)
	}
	if ok, err := w.matches(f, end); err != nil || ok {
		t.Fatal(ok, err)
	}
	for _, e := range []error{syscall.EIO, io.EOF, nil} {
		want := e
		if want != syscall.EIO {
			want = io.ErrUnexpectedEOF
		}
		if ok, err := w.matches(failedRead{f, e}, end); ok || !errors.Is(err, want) {
			t.Fatal(ok, err)
		}
	}
}
