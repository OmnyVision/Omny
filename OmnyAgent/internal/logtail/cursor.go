package logtail

import (
	"bufio"
	"bytes"
	"context"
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
	Path, Name string
	host       string
	store      *outbox.Store
	newID      func() string
	file       *os.File
	reader     *bufio.Reader
	pos        outbox.Position
	offset     int64
	fragment   []byte
	oversized  bool
}

func (s *CursorReader) Close() {
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
	s.reader = nil
	s.fragment = nil
	s.oversized = false
}
func (s *CursorReader) open(ctx context.Context) error {
	key := s.host + "\x00" + s.Name + "\x00" + s.Path
	p, err := s.store.Position(ctx, key)
	fresh := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	path := s.Path
	missing := false
	if !fresh {
		paths := []string{s.Path}
		entries, err := os.ReadDir(filepath.Dir(s.Path))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), filepath.Base(s.Path)+".") {
				paths = append(paths, filepath.Join(filepath.Dir(s.Path), entry.Name()))
			}
		}
		missing = true
		for _, candidate := range paths {
			info, err := os.Stat(candidate)
			if err != nil {
				continue
			}
			id, err := fileID(info)
			if err != nil {
				return err
			}
			if strings.HasPrefix(p.Generation, id) {
				path = candidate
				missing = false
				break
			}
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
		if err = s.store.StartSource(ctx, p); err != nil {
			return err
		}
	} else if !missing && !strings.HasPrefix(p.Generation, prefix) {
		return errors.New("log generation changed while reopening")
	} else if missing || info.Size() < p.Offset {
		next := outbox.Position{Source: key, Generation: prefix + s.newID()}
		if err = s.store.Advance(ctx, p, next, "generation_missing_or_truncated"); err != nil {
			return err
		}
		p = next
	}
	if _, err = f.Seek(p.Offset, io.SeekStart); err != nil {
		return err
	}
	s.file = f
	s.reader = bufio.NewReaderSize(f, 8192)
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
	next := outbox.Position{Source: s.pos.Source, Generation: id + s.newID()}
	if err = s.store.Advance(ctx, s.pos, next, reason); err != nil {
		return err
	}
	s.Close()
	s.file = f
	s.reader = bufio.NewReaderSize(f, 8192)
	s.pos = next
	s.offset = 0
	return nil
}

// ReadNew emits complete lines. After a callback error the next call resumes at the persisted cursor.
func (s *CursorReader) ReadNew(ctx context.Context, appendLine func(outbox.Position, int64, string) error) error {
	if s.file == nil {
		if err := s.open(ctx); err != nil {
			return err
		}
	}
	start := s.offset
	for lines := 0; lines < 256 && s.offset-start < 1<<20 && ctx.Err() == nil; {
		chunk, err := s.reader.ReadSlice('\n')
		s.offset += int64(len(chunk))
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		if !s.oversized {
			if len(s.fragment)+len(chunk) > 65537 {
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
		text := bytes.TrimSuffix(s.fragment, []byte{'\r'})
		next := s.pos
		next.Offset = s.offset
		if s.oversized || len(text) > 65536 {
			err = s.store.Advance(ctx, s.pos, next, "line_too_large")
		} else {
			err = appendLine(s.pos, s.offset, string(text))
		}
		if err != nil {
			s.Close()
			return err
		}
		s.pos = next
		s.fragment = s.fragment[:0]
		s.oversized = false
		lines++
	}
	return nil
}

// NewCursorReader creates a reader that starts at EOF for a previously unseen source.
func NewCursorReader(host, path, name string, store *outbox.Store, newID func() string) *CursorReader {
	return &CursorReader{host: host, Path: path, Name: name, store: store, newID: newID}
}
