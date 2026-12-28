package logtail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"

	"omny.dev/agent/internal/outbox"
)

type window struct {
	data [outbox.WindowSize]byte
	n    int
}

func (w *window) add(b []byte) {
	if len(b) >= len(w.data) {
		b = b[len(b)-len(w.data):]
		w.n = 0
	} else if extra := w.n + len(b) - len(w.data); extra > 0 {
		w.n = copy(w.data[:], w.data[extra:w.n])
	}
	w.n += copy(w.data[w.n:], b)
}

func (w *window) digest() outbox.Digest { return sha256.Sum256(w.data[:w.n]) }

type fileSnapshot interface {
	io.ReaderAt
	Stat() (os.FileInfo, error)
}

var errShrunk = errors.New("log shrank during read")

func readExact(f fileSnapshot, offset int64, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	n, err := f.ReadAt(b, offset)
	if err == nil && n == len(b) {
		return nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < offset+int64(len(b)) {
		return errShrunk
	}
	return io.ErrUnexpectedEOF
}

func readWindow(f fileSnapshot, end int64) (window, error) {
	w := window{n: int(min(end, outbox.WindowSize))}
	err := readExact(f, end-int64(w.n), w.data[:w.n])
	return w, err
}

func (w *window) matches(f fileSnapshot, end int64) (bool, error) {
	var actual [outbox.WindowSize]byte
	if err := readExact(f, end-int64(w.n), actual[:w.n]); err != nil {
		return false, err
	}
	return bytes.Equal(w.data[:w.n], actual[:w.n]), nil
}

// At offset zero the first refused line is the only durable evidence of a rewrite.
func changedFirstLine(f *os.File, o outbox.Observation) (bool, error) {
	if o.Length == 0 {
		return false, nil
	}
	b := make([]byte, o.Length)
	err := readExact(f, 0, b)
	if errors.Is(err, errShrunk) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return sha256.Sum256(b) != o.Digest, nil
}

func (s *CursorReader) newGeneration(ctx context.Context, from outbox.Position, prefix, reason string, remaining []string) (outbox.Position, error) {
	next := outbox.Position{Source: from.Source, Generation: prefix + s.newID()}
	return next, s.store.Rotate(ctx, from, next, reason, remaining)
}

// Only a changed committed prefix proves that accepted lines may be replayed.
// If just the speculative tail changed, discard it and resume at the durable boundary.
func (s *CursorReader) verify(ctx context.Context, hadFragment bool) (bool, error) {
	// Overlapping windows can be verified with one positional read.
	if delta := s.offset - s.pos.Offset; delta > 0 && delta <= outbox.WindowSize {
		n := s.committed.n + int(delta)
		var both [2 * outbox.WindowSize]byte
		err := readExact(s.file, s.offset-int64(n), both[:n])
		if err == nil && bytes.Equal(both[:s.committed.n], s.committed.data[:s.committed.n]) && bytes.Equal(both[n-s.tail.n:n], s.tail.data[:s.tail.n]) {
			return true, nil
		}
		if err != nil && !errors.Is(err, errShrunk) {
			return false, err
		}
	}
	same, err := s.committed.matches(s.file, s.pos.Offset)
	if err != nil && !errors.Is(err, errShrunk) {
		return false, err
	}
	if same && s.offset == s.pos.Offset {
		return true, nil
	}
	prefixIntact := same
	if same {
		same, err = s.tail.matches(s.file, s.offset)
		if err != nil && !errors.Is(err, errShrunk) {
			return false, err
		}
		if same {
			return true, nil
		}
		if s.pos.Offset != 0 && !hadFragment {
			s.rewind = true
			s.fragment = nil
			s.oversized = false
			return false, nil
		}
	}
	reason := "copytruncate_rewrite"
	if errors.Is(err, errShrunk) {
		reason = ""
		if hadFragment {
			reason = "incomplete_rotated_line"
		}
	}
	var anchor window
	var offset int64
	if prefixIntact {
		anchor = s.committed
		offset = s.pos.Offset
	}
	return false, s.restart(ctx, offset, anchor, reason)
}

// A rewrite changes the byte boundary, not the physical file or unlink deadline.
func (s *CursorReader) rewrite(ctx context.Context, from outbox.Position, prefix string, offset int64, anchor window, reason string) (outbox.Position, error) {
	next := outbox.Position{Source: from.Source, Generation: prefix + s.newID(), Offset: offset}
	if err := s.store.Rewrite(ctx, from, next, anchor.digest(), reason); err != nil {
		return from, err
	}
	s.unlinked.offset = offset
	return next, nil
}

// A new generation keeps a zero-length diagnostic at the old boundary from
// colliding with a later skipped line starting at the same byte.
func (s *CursorReader) restart(ctx context.Context, offset int64, anchor window, reason string) error {
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	prefix, err := fileID(info)
	if err != nil {
		return err
	}
	next, err := s.rewrite(ctx, s.pos, prefix, offset, anchor, reason)
	if err != nil {
		return err
	}
	if _, err = s.file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	s.reader.Reset(s.file)
	s.deferred = outbox.Observation{}
	s.pos = next
	s.offset = offset
	s.fragment = nil
	s.oversized = false
	s.committed, s.tail = anchor, anchor
	return nil
}
