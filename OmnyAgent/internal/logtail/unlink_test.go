//go:build cgo && (darwin || linux)

package logtail

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestIS67OldestRemainingArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, "old\n")
		checkFile(t, os.Remove(c.Path))
		checkFile(t, os.WriteFile(c.Path, []byte("first\n"), 0600))
		c.poll()
		for _, line := range []string{"middle", "latest"} {
			checkFile(t, os.Rename(c.Path, c.Path+".1"))
			checkFile(t, os.WriteFile(c.Path, []byte(line+"\n"), 0600))
			time.Sleep(time.Second)
			c.poll()
		}
		time.Sleep(unlinkQuiet)
		for range 5 {
			c.poll()
		}
		if !slices.Equal(c.lines, []string{"middle", "latest"}) {
			t.Fatal(c.lines)
		}
		st, err := c.store.Status(t.Context())
		if err != nil || st.Skips != 1 {
			t.Fatal(st, err)
		}
	})
}

func TestIS67UnlinkedRewrite(t *testing.T) {
	for _, mode := range []string{"archive", "poll", "immediate"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCursorFixture(t, "old\n")
				old := c.file
				checkFile(t, os.Remove(c.Path))
				checkFile(t, os.WriteFile(c.Path, []byte("first\n"), 0600))
				c.poll()
				checkFile(t, os.Rename(c.Path, c.Path+".1"))
				checkFile(t, os.WriteFile(c.Path, []byte("latest\n"), 0600))
				var want []string
				for second := 1; second <= 40; second++ {
					time.Sleep(time.Second)
					if second%4 == 0 && (mode != "archive" || second == 4) {
						checkFile(t, c.writer.Truncate(0))
						line := strings.Repeat(string(rune('a'+second/4)), 4)
						c.write(line + "\n")
						if second < 30 {
							want = append(want, line)
						}
						if mode == "immediate" {
							c.poll()
						}
					}
					c.poll()
					if mode != "archive" && second == 29 && c.file != old {
						t.Fatal("closed before deadline")
					}
					if second == 30 || mode == "archive" && second == 12 {
						if _, err := old.Stat(); !errors.Is(err, os.ErrClosed) {
							t.Fatal("old descriptor retained", second, err)
						}
					}
				}
				if !slices.Equal(c.lines, append(want, "first", "latest")) {
					t.Fatal(c.lines)
				}
			})
		})
	}
}

func TestIS67DanglingArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, "old\n")
		old := c.file
		checkFile(t, os.Remove(c.Path))
		checkFile(t, os.WriteFile(c.Path, []byte("latest\n"), 0600))
		checkFile(t, os.Symlink("missing", c.Path+".1"))
		c.poll()
		time.Sleep(unlinkQuiet)
		c.poll()
		if _, err := old.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
		c.poll()
		c.poll()
		if !slices.Equal(c.lines, []string{"latest"}) {
			t.Fatal(c.lines)
		}
	})
}
