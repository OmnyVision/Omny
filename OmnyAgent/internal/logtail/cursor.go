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
	rewind, waiting bool
	unlinked        unlinkWindow
	successors      outbox.Successors
}

func (s *CursorReader) Close() {
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
	s.deferred = outbox.Observation{}
	s.rewind, s.waiting = false, false
	s.unlinked = unlinkWindow{}
	s.successors = outbox.Successors{}
	s.reader = nil
	s.fragment = nil
	s.oversized = false
}

// Recovery can find the saved inode under non-numeric archive names too.
// An inaccessible candidate only matters if no other path proves a match.
func (s *CursorReader) findGeneration(saved string) (generation, bool, error) {
	active, err := os.Stat(s.Path)
	var firstErr error
	matches := func(info os.FileInfo, err error) bool {
		if err == nil {
			var id string
			id, err = fileID(info)
			if err == nil {
				return strings.HasPrefix(saved, id)
			}
		}
		if !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
		return false
	}
	current := generation{s.Path, active}
	if matches(active, err) {
		return current, true, nil
	}
	dir := filepath.Dir(s.Path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return generation{}, false, err
	}
	prefix := filepath.Base(s.Path) + "."
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Stat(path)
		if matches(info, err) {
			return generation{path, info}, true, nil
		}
	}
	return current, false, firstErr
}

type reopenTarget struct {
	generation
	found     bool
	observed  generations
	remaining []string
	reason    string
}

func (s *CursorReader) locate(ctx context.Context, p outbox.Position) (reopenTarget, error) {
	saved, err := s.store.Successors(ctx, p)
	if err != nil {
		return reopenTarget{}, err
	}
	var target reopenTarget
	if !saved.Unlinked {
		target.generation, target.found, err = s.findGeneration(p.Generation)
		if err != nil || len(saved.IDs) == 0 {
			return target, err
		}
	}
	files, err := s.generations()
	if err != nil {
		return reopenTarget{}, err
	}
	n, reason, err := files.successor(saved.IDs)
	if err != nil {
		return reopenTarget{}, err
	}
	// While stopped, the filesystem may have reused the cursor inode for
	// a file newer than one of its known successors, even at offset zero.
	if target.found && !files.precedes(n, target.info) {
		target.observed = files
		target.remaining = saved.IDs
		return target, nil
	}
	_, err = s.store.Deferred(ctx, p)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return reopenTarget{}, err
	}
	if !saved.Unlinked || err == nil {
		reason = "generation_missing_or_truncated"
	}
	remaining, err := files.following(n)
	return reopenTarget{generation: files[n], observed: files, remaining: remaining, reason: reason}, err
}

func (s *CursorReader) open(ctx context.Context, open func(string) (*os.File, error)) error {
	key := s.host + "\x00" + s.Name + "\x00" + s.Path
	p, saved, err := s.store.Checkpoint(ctx, key)
	fresh := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	target := reopenTarget{generation: generation{path: s.Path}}
	retired := retiredGeneration(p.Generation)
	if !fresh && !retired {
		target, err = s.locate(ctx, p)
		if err != nil {
			return err
		}
		if target.info == nil {
			return &os.PathError{Op: "stat", Path: s.Path, Err: os.ErrNotExist}
		}
	}
	f, err := open(target.path)
	if err != nil {
		if retired && os.IsNotExist(err) {
			s.waiting = true
			return nil
		}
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
	if target.info != nil && !os.SameFile(info, target.info) {
		return errors.New("log generation changed while reopening")
	}
	prefix, err := fileID(info)
	if err != nil {
		return err
	}
	if fresh {
		p = outbox.Position{Source: key, Generation: prefix + s.newID(), Offset: info.Size()}
	}
	if target.observed != nil {
		after, err := s.generations()
		if err != nil {
			return err
		}
		if !target.observed.same(after) {
			return errors.New("log generations changed while recovering replacement")
		}
	}
	if retired || target.observed != nil && !target.found {
		p, err = s.newGeneration(ctx, p, prefix, target.reason, target.remaining)
		if err != nil {
			return err
		}
		s.committed, s.tail = window{}, window{}
		s.pos, s.offset = p, 0
	} else if err = s.restoreBoundary(ctx, f, p, saved, prefix, fresh, !fresh && !target.found); err != nil {
		return err
	}
	if _, err = f.Seek(s.pos.Offset, io.SeekStart); err != nil {
		return err
	}
	s.file = f
	s.successors.IDs = target.remaining
	s.waiting = false
	s.reader = bufio.NewReaderSize(f, readerSize)
	return nil
}

// An unsuccessful append may leave the descriptor as the last copy of the
// refused bytes. Discard read-ahead and revalidate the durable boundary on it.
func (s *CursorReader) resume(ctx context.Context) error {
	p, saved, err := s.store.Checkpoint(ctx, s.pos.Source)
	if err != nil {
		return err
	}
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	prefix, err := fileID(info)
	if err != nil {
		return err
	}
	if p.Generation != s.pos.Generation || !strings.HasPrefix(p.Generation, prefix) {
		s.Close()
		return errors.New("log generation changed during retry")
	}
	if err = s.restoreBoundary(ctx, s.file, p, saved, prefix, false, false); err != nil {
		return err
	}
	if _, err = s.file.Seek(s.pos.Offset, io.SeekStart); err != nil {
		return err
	}
	s.reader.Reset(s.file)
	s.rewind = false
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
		if missing {
			p, err = s.newGeneration(ctx, p, prefix, reason, nil)
		} else {
			p, err = s.rewrite(ctx, p, prefix, 0, window{}, reason)
		}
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
func (s *CursorReader) generations() (generations, error) {
	entries, err := os.ReadDir(filepath.Dir(s.Path))
	if err != nil {
		return nil, err
	}
	files := make(generations)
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
		if n > 0 && os.IsNotExist(err) {
			broken, checkErr := danglingArchive(path)
			if checkErr != nil {
				return nil, checkErr
			}
			if broken {
				continue
			}
		}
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
	if ok != (active != nil) || ok && !os.SameFile(current.info, active) {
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
	reason := ""
	if number < 0 && len(s.successors.IDs) > 0 {
		nextNumber, reason, err = files.successor(s.successors.IDs)
		if err != nil {
			return err
		}
	} else {
		for n := range files {
			if nextNumber < n && n < number {
				nextNumber = n
			}
		}
		if number < 0 {
			reason = "rotation_order_unknown"
		} else if number > nextNumber+1 {
			reason = "rotation_gap"
		}
	}
	chosen, exists := files[nextNumber]
	if !exists {
		// The replacement also disappeared before it could be pinned.
		return s.retire(ctx)
	}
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
	remaining, err := files.following(nextNumber)
	if err != nil {
		return err
	}
	after, err := s.generations()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !files.same(after) {
		return nil
	}
	if s.offset > s.pos.Offset && (reason == "" || s.UnlinkedAtEOF()) {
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
	// A late write during directory validation still belongs to the old file.
	if old, err = s.file.Stat(); err != nil || old.Size() != s.offset {
		return err
	}
	if gone, err := unlinked(old); err != nil || gone && !s.UnlinkedAtEOF() {
		return err
	}
	next, err := s.newGeneration(ctx, s.pos, id, reason, remaining)
	if err != nil {
		return err
	}
	s.committed, s.tail = window{}, window{}
	s.Close()
	s.successors.IDs = remaining
	s.file = f
	s.reader = bufio.NewReaderSize(f, readerSize)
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
	readerSize      = 8192
	maxLinesPerPoll = 256
	maxBytesPerPoll = 1 << 20
	maxLineBytes    = 64 << 10
)

// ReadNew emits complete lines. After a callback error the next call resumes at the persisted cursor.
func (s *CursorReader) ReadNew(ctx context.Context, appendLine func(Line) error) (result error) {
	defer func() {
		if result != nil && s.file != nil {
			if ctx.Err() != nil || errors.Is(result, os.ErrClosed) {
				s.Close()
				return
			}
			s.rewind = true
			s.fragment = nil
			s.oversized = false
			s.reader.Reset(s.file)
		}
		// Line.raw owns its bytes. Reuse scratch within a poll, then keep
		// only a small buffer or an unfinished line that needs the capacity.
		if cap(s.fragment) > readerSize && len(s.fragment) <= readerSize {
			s.fragment = append([]byte(nil), s.fragment...)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.file == nil {
		if s.waiting {
			if _, err := os.Stat(s.Path); os.IsNotExist(err) {
				return nil
			} else if err != nil {
				return err
			}
		}
		if err := s.open(ctx, openLog); err != nil || s.file == nil {
			return err
		}
	} else if s.rewind {
		if err := s.resume(ctx); err != nil {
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
				// Grow once for long lines instead of repeatedly copying the prefix.
				if need := len(s.fragment) + len(chunk); need > 2*readerSize && need > cap(s.fragment) {
					b := make([]byte, len(s.fragment), maxLineBytes+2)
					copy(b, s.fragment)
					s.fragment = b
				}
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
			return s.atEOF(ctx)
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
			if errors.Is(err, outbox.ErrLogQuota) || errors.Is(err, outbox.ErrQueueQuota) {
				if observeErr := s.observeOnRefusal(ctx); observeErr != nil {
					return observeErr
				}
			}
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
