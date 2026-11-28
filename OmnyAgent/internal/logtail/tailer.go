// Package logtail читает новые строки из лог-файлов (семантика tail -F).
package logtail

import (
	"bufio"
	"bytes"
	"io"
	"os"
)

// maxLineSize — максимальная длина строки лога (байт). Более длинные обрезаются.
const maxLineSize = 64 * 1024

// Tailer читает только новые строки из файла и переживает ротацию.
type Tailer struct {
	path     string
	f        *os.File
	r        *bufio.Reader
	offset   int64
	inode    uint64
	fragment []byte
	oversize bool
	skipped  uint64
}

// Open открывает файл и позиционируется в конец (существующее содержимое пропускается).
func Open(path string) (*Tailer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		return nil, err
	}
	t := &Tailer{path: path, f: f, r: bufio.NewReaderSize(f, maxLineSize)}
	t.offset, _ = f.Seek(0, io.SeekCurrent)
	t.inode = inodeOf(f)
	return t, nil
}

// ReadNew возвращает новые строки с момента последнего вызова (неблокирующе).
func (t *Tailer) ReadNew() ([]string, error) {
	var lines []string
	for {
		chunk, err := t.r.ReadSlice('\n')
		t.offset += int64(len(chunk))
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		if !t.oversize {
			if len(t.fragment)+len(chunk) > maxLineSize {
				t.oversize = true
				t.fragment = nil
			} else {
				t.fragment = append(t.fragment, chunk...)
			}
		}
		if err == nil {
			if t.oversize {
				t.skipped++
			} else {
				lines = append(lines, string(bytes.TrimSuffix(t.fragment, []byte{'\r'})))
			}
			t.fragment = t.fragment[:0]
			t.oversize = false
			continue
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != io.EOF {
			return lines, err
		}
		// EOF: проверяем ротацию (copytruncate/rename) и перечитываем.
		if t.rotated() {
			if err := t.reopen(); err != nil {
				return lines, err
			}
			continue
		}
		break
	}
	return lines, nil
}

// Close закрывает файл.
func (t *Tailer) Close() error {
	if t.f == nil {
		return nil
	}
	return t.f.Close()
}

// rotated сообщает, был ли файл обрезан или заменён.
func (t *Tailer) rotated() bool {
	fi, err := os.Stat(t.path)
	if err != nil {
		return false
	}
	if fi.Size() < t.offset {
		return true
	}
	return inodeOfFileInfo(fi) != t.inode
}

// reopen переоткрывает файл с начала (после ротации).
func (t *Tailer) reopen() error {
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	t.f.Close()
	t.f = f
	t.r = bufio.NewReaderSize(f, maxLineSize)
	if t.oversize || len(t.fragment) > 0 {
		t.skipped++
	}
	t.fragment = nil
	t.oversize = false
	t.offset = 0
	t.inode = inodeOf(f)
	return nil
}

// Skipped returns the number of oversized lines and incomplete rotated fragments.
func (t *Tailer) Skipped() uint64 { return t.skipped }
