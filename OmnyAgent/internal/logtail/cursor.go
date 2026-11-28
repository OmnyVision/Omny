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
	"strings"

	"omny.dev/agent/internal/outbox"
)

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
	f, err := os.Open(path)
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
	prefix, err := fileID(info)
	if err != nil {
		return err
	}
	if fresh {
		p = outbox.Position{Source: key, Generation: prefix + s.newID(), Offset: info.Size()}
		if err = s.store.StartSource(ctx, p); err != nil {
			return err
		}
	} else if missing || !strings.HasPrefix(p.Generation, prefix) || info.Size() < p.Offset {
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
			next := outbox.Position{Source: s.pos.Source, Generation: prefix + s.newID()}
			reason := ""
			if s.offset > s.pos.Offset {
				reason = "incomplete_rotated_line"
			}
			if e = s.store.Advance(ctx, s.pos, next, reason); e != nil {
				return e
			}
			s.Close()
			return nil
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
			return err
		}
		s.pos = next
		s.fragment = s.fragment[:0]
		s.oversized = false
		lines++
	}
	return nil
}

func NewCursorReader(host, path, name string, store *outbox.Store, newID func() string) *CursorReader {
	return &CursorReader{host: host, Path: path, Name: name, store: store, newID: newID}
}
