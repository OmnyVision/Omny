//go:build cgo && (darwin || linux)

package logtail

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"omny.dev/agent/internal/outbox"
)

type cursorFixture struct {
	*CursorReader
	writer *os.File
	lines  []string
	t      *testing.T
}

func checkFile(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newCursorFixture(t *testing.T, initial string) *cursorFixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "app")
	checkFile(t, os.WriteFile(path, []byte(initial), 0600))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	checkFile(t, err)
	t.Cleanup(func() { checkFile(t, f.Close()) })
	db, err := sql.Open("sqlite3", ":memory:")
	checkFile(t, err)
	t.Cleanup(func() { checkFile(t, db.Close()) })
	q, err := outbox.Open(t.Context(), db, 8192)
	checkFile(t, err)
	t.Cleanup(func() { checkFile(t, q.Close()) })
	id := 0
	r := NewCursorReader("vm", path, "app", q, func() string { id++; return strconv.Itoa(id) })
	t.Cleanup(r.Close)
	c := &cursorFixture{CursorReader: r, writer: f, t: t}
	c.poll()
	return c
}

func (c *cursorFixture) write(text string) {
	c.t.Helper()
	_, err := c.writer.WriteString(text)
	checkFile(c.t, err)
}

func (c *cursorFixture) poll() {
	c.t.Helper()
	checkFile(c.t, c.ReadNew(c.t.Context(), func(l Line) error {
		c.lines = append(c.lines, l.Message())
		return c.store.Append(c.t.Context(), "log data", fmt.Sprint(len(c.lines)), []byte("{}"), &l.Boundary, l.End)
	}))
}

func TestIS67Reopen(t *testing.T) {
	c := newCursorFixture(t, "prefix\n")
	pos := c.pos
	c.write("pending\n")
	c.Close()
	dir := filepath.Dir(c.Path)
	checkFile(t, os.Chmod(dir, 0300))
	defer func() { checkFile(t, os.Chmod(dir, 0700)) }()
	if _, err := os.ReadDir(dir); err == nil {
		t.Log("listing permitted for privileged user")
	}
	c.poll()
	if !slices.Equal(c.lines, []string{"pending"}) || c.pos.Generation != pos.Generation {
		t.Fatal(c.lines, c.pos)
	}
	checkFile(t, os.Chmod(dir, 0700))
	c.Close()
	pos = c.pos
	var swapped *os.File
	err := c.open(t.Context(), func(name string) (*os.File, error) {
		checkFile(t, os.Rename(name, name+".previous"))
		checkFile(t, os.WriteFile(name, []byte("other\n"), 0600))
		var e error
		swapped, e = openLog(name)
		return swapped, e
	})
	if err == nil || swapped == nil {
		t.Fatal(err)
	}
	if _, err := swapped.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("replacement descriptor still open", err)
	}
	if p, err := c.store.Position(t.Context(), pos.Source); err != nil || p != pos {
		t.Fatal(p, err)
	}
}

func TestIS67FragmentCapacity(t *testing.T) {
	c := newCursorFixture(t, "")
	long := strings.Repeat("x", maxLineBytes)
	c.write(long + "\r\n")
	c.poll()
	if cap(c.fragment) > readerSize || len(c.lines) != 1 || c.lines[0] != long {
		t.Fatal(cap(c.fragment), len(c.lines))
	}
	c.write(long + "\n\xe2")
	c.poll()
	if cap(c.fragment) > readerSize || string(c.fragment) != "\xe2" {
		t.Fatal(cap(c.fragment), c.fragment)
	}
	ptr := &c.fragment[0]
	c.poll()
	if ptr != &c.fragment[0] {
		t.Fatal("copied idle fragment")
	}
	c.write("\x82\xac\r")
	c.poll()
	c.write("\n" + long + "x\r")
	c.poll()
	c.write("\n\n" + long[:65535] + "\n")
	c.poll()
	if !slices.Equal(c.lines, []string{long, long, "€", "", long[:65535]}) {
		t.Fatal("wrong message boundaries")
	}
	c.write(strings.Repeat("y", maxBytesPerPoll+10))
	before := c.offset
	c.poll()
	if !c.oversized || c.offset-before > maxBytesPerPoll {
		t.Fatal(c.oversized, c.offset)
	}
	c.write("\n" + strings.Repeat("s\n", 257))
	c.poll()
	if len(c.lines) != 260 {
		t.Fatal(len(c.lines))
	}
	c.poll()
	if st, err := c.store.Status(t.Context()); err != nil || st.Skips != 2 || st.Logs != 262 {
		t.Fatal(st, err)
	}
	c.Close()
	c.Close()
	if c.file != nil || c.reader != nil || cap(c.fragment) != 0 {
		t.Fatal("retained buffers")
	}
}

func TestIS67UnlinkedEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, strings.Repeat("x", 8<<20))
		old := c.file
		checkFile(t, os.Remove(c.Path))
		c.poll()
		time.Sleep(unlinkQuiet - time.Millisecond)
		c.poll()
		if _, err := old.Stat(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
		c.poll()
		if _, err := old.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatal("descriptor retained", err)
		}
		for range 4 {
			c.poll()
		}
		c.Close()
		c.poll()
		checkFile(t, os.WriteFile(c.Path, []byte("new\n"), 0600))
		c.poll()
		if !slices.Equal(c.lines, []string{"new"}) {
			t.Fatal(c.lines)
		}
	})
}

func TestIS67LateWrites(t *testing.T) {
	for _, replacement := range []bool{false, true} {
		t.Run(fmt.Sprint(replacement), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCursorFixture(t, "")
				old := c.file
				checkFile(t, os.Remove(c.Path))
				c.poll()
				if replacement {
					checkFile(t, os.WriteFile(c.Path, []byte("new\n"), 0600))
				}
				time.Sleep(4 * time.Second)
				c.write("late\npar")
				c.poll()
				time.Sleep(4 * time.Second)
				c.write("tial\n" + strings.Repeat("x", 65539))
				c.poll()
				if !c.oversized {
					t.Fatal("lost partial line")
				}
				for range 5 {
					time.Sleep(4 * time.Second)
					c.write("x")
					c.poll()
					if c.file != old {
						t.Fatal("closed early")
					}
				}
				time.Sleep(2 * time.Second)
				c.poll()
				if _, err := old.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Fatal("extension bound", err)
				}
				if !replacement {
					c.Close()
					checkFile(t, os.WriteFile(c.Path, []byte("new\n"), 0600))
				}
				c.poll()
				c.poll()
				if !slices.Equal(c.lines, []string{"late", "partial", "new"}) {
					t.Fatal(c.lines)
				}
				if st, err := c.store.Status(t.Context()); err != nil || st.Skips != 1 {
					t.Fatal(st, err)
				}
			})
		})
	}
}

func TestIS67LinkedArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, "")
		checkFile(t, os.Link(c.Path, c.Path+".2"))
		checkFile(t, os.Remove(c.Path))
		c.poll()
		time.Sleep(2 * unlinkLimit)
		c.poll()
		c.write("old\n")
		checkFile(t, os.WriteFile(c.Path+".1", []byte("middle\n"), 0600))
		checkFile(t, os.WriteFile(c.Path, []byte("new\n"), 0600))
		for range 4 {
			c.poll()
		}
		if !slices.Equal(c.lines, []string{"old", "middle", "new"}) {
			t.Fatal(c.lines)
		}
	})
}

func TestIS67RotationDuringUnlinkWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, "")
		checkFile(t, os.Remove(c.Path))
		checkFile(t, os.WriteFile(c.Path, []byte("first\n"), 0600))
		c.poll()
		checkFile(t, os.Rename(c.Path, c.Path+".2"))
		checkFile(t, os.WriteFile(c.Path+".1", []byte("middle\n"), 0600))
		checkFile(t, os.WriteFile(c.Path, []byte("latest\n"), 0600))
		c.write("late\n")
		c.poll()
		time.Sleep(unlinkQuiet)
		for range 4 {
			c.poll()
		}
		if !slices.Equal(c.lines, []string{"late", "first", "middle", "latest"}) {
			t.Fatal(c.lines)
		}
	})
}
