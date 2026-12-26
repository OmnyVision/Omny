package logtail

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"
)

const (
	unlinkQuiet = 5 * time.Second
	unlinkLimit = 30 * time.Second
)

type unlinkWindow struct {
	first, last time.Time
	offset      int64
	successor   os.FileInfo
}

func (w *unlinkWindow) expired(now time.Time, offset int64) bool {
	if w.first.IsZero() {
		w.first = now
		w.last = now
	}
	if w.offset != offset {
		w.last = now
		w.offset = offset
	}
	return now.Sub(w.last) >= unlinkQuiet || now.Sub(w.first) >= unlinkLimit
}

func (s *CursorReader) UnlinkedAtEOF() bool { return !s.unlinked.first.IsZero() }

// The opaque suffix distinguishes a retired checkpoint even if the filesystem
// recycles its inode. Older agents also resume from the saved zero offset.
func retiredGeneration(generation string) bool {
	_, rest, _ := strings.Cut(generation, "/")
	_, suffix, _ := strings.Cut(rest, "/")
	return strings.HasPrefix(suffix, "retired:")
}

func (s *CursorReader) atEOF(ctx context.Context) error {
	current, err := os.Stat(s.Path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	old, err := s.file.Stat()
	if err != nil {
		return err
	}
	if old.Size() != s.offset {
		return nil
	}
	if current != nil && os.SameFile(old, current) {
		return nil
	}
	gone, err := unlinked(old)
	if err != nil {
		return err
	}
	if gone {
		// A replacement may itself rotate during the grace period. Remember
		// the first observed identity, never an unverified archive name.
		if current != nil && current.Mode().IsRegular() && s.unlinked.successor == nil {
			s.unlinked.successor = current
		}
		if !s.unlinked.expired(time.Now(), s.offset) {
			return nil
		}
	}
	if current != nil && !current.Mode().IsRegular() {
		return errors.New("log source is not a regular file")
	}
	if current != nil || s.unlinked.successor != nil {
		return s.rotate(ctx, current, openLog)
	}
	if !gone {
		return nil
	}

	return s.retire(ctx)
}

func (s *CursorReader) retire(ctx context.Context) error {
	// Recheck both the bytes and the open descriptor before retiring it.
	if ok, err := s.verify(ctx, s.offset > s.pos.Offset); err != nil || !ok {
		return err
	}
	old, err := s.file.Stat()
	if err != nil || old.Size() != s.offset {
		return err
	}
	prefix, err := fileID(old)
	if err != nil {
		return err
	}
	reason := ""
	if s.offset > s.pos.Offset {
		reason = "incomplete_rotated_line"
	}
	if _, err = s.newGeneration(ctx, s.pos, prefix+"retired:", reason); err != nil {
		return err
	}
	s.Close()
	s.waiting = true
	return nil
}
