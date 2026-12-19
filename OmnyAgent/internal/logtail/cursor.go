package logtail

import (
	"bufio"

	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"omny.dev/agent/internal/outbox"
)

// CursorReader follows regular files and persists acknowledged offsets across rotations.
type CursorReader struct {
	Path, Name      string
	host            string
	store           *outbox.Store
	newID           func() string
	file            *os.File
	reader          *bufio.Reader
	pos             outbox.Position
	offset          int64
	fragment        []byte
	oversized       bool
	committed, tail window
	deferred        outbox.Observation
}

func (s *CursorReader) Close() {
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
	s.deferred = outbox.Observation{}
	s.reader = nil
	s.fragment = nil
	s.oversized = false
}

// Recovery can find the saved inode under non-numeric archive names too.
// An inaccessible candidate only matters if no other path proves a match.
func (s *CursorReader) findGeneration(generation string) (string, bool, error) {
	dir := filepath.Dir(s.Path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	paths := []string{s.Path}
	prefix := filepath.Base(s.Path) + "."
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	var firstErr error
	for _, path := range paths {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil {
			var id string
			id, err = fileID(info)
			if err == nil && strings.HasPrefix(generation, id) {
				return path, true, nil
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return s.Path, false, firstErr
}

func (s *CursorReader) open(ctx context.Context) error {
	key := s.host + "\x00" + s.Name + "\x00" + s.Path
	p, saved, err := s.store.Checkpoint(ctx, key)
	fresh := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	path := s.Path
	var found bool
	if !fresh {
		path, found, err = s.findGeneration(p.Generation)
		if err != nil {
			return err
		}
	}
	f, err := openLog(path)
	if err != nil {
		return err
	}
	defer func() {
		if s.file == nil {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("log source is not a regular file")
	}
	prefix, err := fileID(info)
	if err != nil {
		return err
	}
	if fresh {
		p = outbox.Position{Source: key, Generation: prefix + s.newID(), Offset: info.Size()}
	} else if found && !strings.HasPrefix(p.Generation, prefix) {
		return errors.New("log generation changed while reopening")
	}
	if err = s.restoreBoundary(ctx, f, p, saved, prefix, fresh, !fresh && !found); err != nil {
		return err
	}
	if _, err = f.Seek(s.pos.Offset, io.SeekStart); err != nil {
		return err
	}
	s.file = f
	s.reader = bufio.NewReaderSize(f, 8192)
	return nil
}

// Validate the pinned file before seeking. A legacy cursor is anchored at its
// previous offset, even if the file has grown since the old agent stopped.
func (s *CursorReader) restoreBoundary(ctx context.Context, f *os.File, p outbox.Position, saved *outbox.Digest, prefix string, fresh, missing bool) error {
	var err error
	var w window
	reason := ""
	if missing {
		reason = "generation_missing_or_truncated"
	} else {
		w, err = readWindow(f, p.Offset)
		switch {
		case !fresh && errors.Is(err, errShrunk):
			reason = "generation_missing_or_truncated"
		case err != nil:
			return err
		case saved != nil && w.digest() != *saved:
			reason = "copytruncate_rewrite"
		case !fresh:
			o, e := s.store.Deferred(ctx, p)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			s.deferred = o
			if p.Offset != 0 {
				break
			}
			changed, err := changedFirstLine(f, o)
			if err != nil {
				return err
			}
			if changed {
				reason = "copytruncate_rewrite"
			}
		}
	}
	if reason != "" {
		s.deferred = outbox.Observation{}
		p, err = s.newGeneration(ctx, p, prefix, reason)
		w = window{}
	} else if saved == nil {
		err = s.store.Initialize(ctx, p, w.digest(), fresh)
	}
	if err != nil {
		return err
	}
	s.committed, s.tail = w, w
	s.pos = p
	s.offset = p.Offset
	return nil
}

type generation struct {
	path string
	info os.FileInfo
}

// Generation zero is the active file. Only canonical positive numbers define archive order.
func (s *CursorReader) generations() (map[int]generation, error) {
	entries, err := os.ReadDir(filepath.Dir(s.Path))
	if err != nil {
		return nil, err
	}
	files := make(map[int]generation)
	base := filepath.Base(s.Path)
	for _, entry := range entries {
		n := 0
		if entry.Name() != base {
			suffix, ok := strings.CutPrefix(entry.Name(), base+".")
			if !ok {
				continue
			}
			n, err = strconv.Atoi(suffix)
			if err != nil || n < 1 || strconv.Itoa(n) != suffix {
				continue
			}
		}
		path := filepath.Join(filepath.Dir(s.Path), entry.Name())
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			files[n] = generation{path, info}
		}
	}
	return files, nil
}

func openLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// Pin the selected inode before committing the cursor. A changed directory view
// leaves the old descriptor and cursor intact for the next poll.
func (s *CursorReader) rotate(ctx context.Context, active os.FileInfo, open func(string) (*os.File, error)) error {
	files, err := s.generations()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	current, ok := files[0]
	if !ok || !os.SameFile(current.info, active) {
		return nil
	}
	old, err := s.file.Stat()
	if err != nil {
		return err
	}
	number := -1
	for n, f := range files {
		if os.SameFile(old, f.info) {
			number = n
			break
		}
	}
	nextNumber := 0
	for n := range files {
		if nextNumber < n && n < number {
			nextNumber = n
		}
	}
	chosen := files[nextNumber]
	f, err := open(chosen.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if s.file != f {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, chosen.info) {
		return nil
	}
	after, err := s.generations()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(files) != len(after) {
		return nil
	}
	for n, g := range files {
		other, ok := after[n]
		if !ok || !os.SameFile(g.info, other.info) {
			return nil
		}
	}
	reason := ""
	switch {
	case number < 0:
		reason = "rotation_order_unknown"
	case number > nextNumber+1:
		reason = "rotation_gap"
	case s.offset > s.pos.Offset:
		reason = "incomplete_rotated_line"
	}
	id, err := fileID(info)
	if err != nil {
		return err
	}
	ok, err = s.verify(ctx, s.offset > s.pos.Offset)
	if err != nil || !ok {
		return err
	}
	next, err := s.newGeneration(ctx, s.pos, id, reason)
	if err != nil {
		return err
	}
	s.committed, s.tail = window{}, window{}
	s.Close()
	s.file = f
	s.reader = bufio.NewReaderSize(f, 8192)
	s.pos = next
	s.offset = 0
	return nil
}

// Line owns its raw bytes, including the original line ending.
type Line struct {
	Boundary outbox.LogBoundary
	End      int64
	Previous outbox.Observation
	raw      string
}

func (l Line) Message() string       { return strings.TrimSuffix(strings.TrimSuffix(l.raw, "\n"), "\r") }
func (l Line) Digest() outbox.Digest { return sha256.Sum256([]byte(l.raw)) }

const (
	maxLinesPerPoll = 256
	maxBytesPerPoll = 1 << 20
	maxLineBytes    = 64 << 10
)

// ReadNew emits complete lines. After a callback error the next call resumes at the persisted cursor.
func (s *CursorReader) ReadNew(ctx context.Context, appendLine func(Line) error) (result error) {
	defer func() {
		if result != nil {
			s.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.file == nil {
		if err := s.open(ctx); err != nil {
			return err
		}
	} else if ok, err := s.verify(ctx, s.offset > s.pos.Offset); err != nil || !ok {
		return err
	}
	// Only a fragment carried across polls was observed before this read.
	start := s.offset
	for lines := 0; lines < maxLinesPerPoll && s.offset-start < maxBytesPerPoll && ctx.Err() == nil; {
		// Reserve room for one full ReadSlice, including a partial line.
		if maxBytesPerPoll-(s.offset-start) < int64(s.reader.Size()) {
			break
		}
		chunk, err := s.reader.ReadSlice('\n')
		s.tail.add(chunk)
		s.offset += int64(len(chunk))
		if !s.oversized {
			if len(s.fragment)+len(chunk) > maxLineBytes+2 {
				s.oversized = true
				s.fragment = nil
			} else {
				s.fragment = append(s.fragment, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if len(chunk) > 0 {
				if ok, e := s.verify(ctx, start > s.pos.Offset); e != nil || !ok {
					return e
				}
			}
			current, e := os.Stat(s.Path)
			if os.IsNotExist(e) {
				return nil
			}
			if e != nil {
				return e
			}
			prefix, e := fileID(current)
			if e != nil {
				return e
			}
			if strings.HasPrefix(s.pos.Generation, prefix) && current.Size() >= s.offset {
				return nil
			}
			return s.rotate(ctx, current, openLog)
		}
		if err != nil {
			return err
		}
		if ok, e := s.verify(ctx, start > s.pos.Offset); e != nil || !ok {
			return e
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		line := Line{Boundary: outbox.LogBoundary{From: s.pos, Window: s.tail.digest()}, End: s.offset, Previous: s.deferred, raw: string(s.fragment)}
		next := line.Boundary.At(line.End)
		if s.oversized || len(line.Message()) > maxLineBytes {
			err = s.store.Advance(ctx, s.pos, next, line.Boundary.Window, "line_too_large")
		} else {
			err = appendLine(line)
		}
		if err != nil {
			return err
		}
		s.deferred = outbox.Observation{}
		s.pos = next
		s.committed = s.tail
		s.fragment = s.fragment[:0]
		s.oversized = false
		lines++
	}
	return ctx.Err()
}

// NewCursorReader creates a reader that starts at EOF for a previously unseen source.
func NewCursorReader(host, path, name string, store *outbox.Store, newID func() string) *CursorReader {
	return &CursorReader{host: host, Path: path, Name: name, store: store, newID: newID}
}
