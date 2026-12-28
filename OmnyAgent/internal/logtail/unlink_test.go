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

	"omny.dev/agent/internal/outbox"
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

func TestIS67ReopenSuccessiveArchives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCursorFixture(t, "A\n")
		ctx := t.Context()
		old, pos := c.file, c.pos
		checkFile(t, os.Remove(c.Path))
		checkFile(t, os.WriteFile(c.Path, []byte("B\n"), 0600))
		c.poll()
		checkFile(t, os.Rename(c.Path, c.Path+".1"))
		checkFile(t, os.WriteFile(c.Path, []byte("C\n"), 0600))
		c.poll()
		time.Sleep(unlinkQuiet)
		if len(c.successors.IDs) != 2 {
			t.Fatal(c.successors)
		}
		saved := slices.Clone(c.successors.IDs)
		c.Close()
		checkFile(t, c.open(ctx, openLog))
		if c.file == old || c.pos == pos || c.pos.Offset != 0 || c.UnlinkedAtEOF() || c.successors.Unlinked || !slices.Equal(c.successors.IDs, saved[1:]) {
			t.Fatal(c.pos, c.successors)
		}
		c.Close()
		checkFile(t, c.open(ctx, openLog))
		checkFile(t, os.Rename(c.Path, c.Path+".1"))
		checkFile(t, os.WriteFile(c.Path, []byte("D\n"), 0600))
		c.poll()
		if !c.UnlinkedAtEOF() || !c.successors.Unlinked || len(c.successors.IDs) != 2 {
			t.Fatal(c.successors)
		}
		time.Sleep(unlinkQuiet)
		for range 4 {
			c.poll()
		}
		if !slices.Equal(c.lines, []string{"B", "C", "D"}) {
			t.Fatal(c.lines)
		}
		st, err := c.store.Status(ctx)
		if err != nil || st.Skips != 0 {
			t.Fatal(st, err)
		}
	})
}

// Simulate inode reuse even on filesystems that never recycle it in this test.
func TestIS67ReusedInodeAfterStop(t *testing.T) {
	for _, mode := range []string{"active", "archive", "rescan"} {
		t.Run(mode, func(t *testing.T) {
			c := newCursorFixture(t, "A\n")
			ctx := t.Context()
			a := c.pos
			c.Close()
			checkFile(t, os.Remove(c.Path))
			create := func(path, message string) string {
				t.Helper()
				checkFile(t, os.WriteFile(path, []byte(message+"\n"), 0600))
				info, err := os.Stat(path)
				checkFile(t, err)
				id, err := fileID(info)
				checkFile(t, err)
				return id
			}
			archive, recycled := c.Path+".1", c.Path
			want := []string{"C", "D"}
			if mode == "archive" {
				archive, recycled = c.Path+".2", c.Path+".1"
				create(c.Path, "E")
				want = append(want, "E")
			}
			next := create(archive, "C")
			b := outbox.Position{Source: a.Source, Generation: create(recycled, "D") + "old-B"}
			checkFile(t, c.store.Rotate(ctx, a, b, "", []string{next}))
			if mode == "rescan" {
				err := c.open(ctx, func(path string) (*os.File, error) {
					f, err := openLog(path)
					checkFile(t, err)
					checkFile(t, os.Rename(c.Path, c.Path+".2"))
					return f, nil
				})
				if err == nil || c.file != nil {
					t.Fatal("accepted a changing directory")
				}
				p, err := c.store.Position(ctx, b.Source)
				checkFile(t, err)
				saved, err := c.store.Successors(ctx, p)
				checkFile(t, err)
				if p != b || saved.Unlinked || !slices.Equal(saved.IDs, []string{next}) {
					t.Fatal(p, saved)
				}
				checkFile(t, os.Rename(c.Path+".2", c.Path))
			}
			for range 5 {
				c.poll()
			}
			if !slices.Equal(c.lines, want) {
				t.Fatalf("got %q, want %q", c.lines, want)
			}
		})
	}
}
