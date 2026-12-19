//go:build cgo && (linux || darwin)

package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"omny.dev/agent/internal/logtail"
)

func TestRotationArchiveLookup(t *testing.T) {
	for _, tc := range []string{"normal", "noise", "nonstandard", "unavailable"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			path := filepath.Join(dir, "app.log")
			q, finish := openQueue(t, filepath.Join(dir, "queue.db"))
			defer finish()
			src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
			defer src.Close()
			c := LogCollector{host: "vm", store: q}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			writeLogFile(t, path, "old\n")
			must(c.read(ctx, src))
			p, d, err := q.Checkpoint(ctx, "vm\x00app\x00"+path)
			must(err)
			if d == nil || p.Offset != 4 {
				t.Fatal(p, d)
			}
			writeLogFile(t, path, "old\npending\n")
			src.Close()
			archive := path + ".1"
			if tc == "nonstandard" {
				archive = path + ".previous"
			}
			must(os.Rename(path, archive))
			writeLogFile(t, path, "next\n")
			switch tc {
			case "noise", "nonstandard":
				must(os.Symlink("app.log.0", path+".0"))
			case "unavailable":
				hidden := filepath.Join(dir, "saved")
				must(os.Rename(archive, hidden))
				must(os.Symlink("app.log.1", archive))
				if err = c.read(ctx, src); !errors.Is(err, syscall.ELOOP) {
					t.Fatal(err)
				}
				got, w, err := q.Checkpoint(ctx, p.Source)
				must(err)
				if got != p || w == nil || *w != *d {
					t.Fatal("cursor changed", got, w)
				}
				assertLogMessages(t, q)
				must(os.Remove(archive))
				must(os.Rename(hidden, archive))
			}
			for range 4 {
				must(c.read(ctx, src))
			}
			assertLogMessages(t, q, "pending", "next")
			st, err := q.Status(ctx)
			must(err)
			if tc != "nonstandard" && st.Skips != 0 {
				t.Fatal(st)
			}
		})
	}
}

func TestRotationDiscardedTail(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, fragment, replacement, reason string
	}{
		{"clean", "old\n", "", "n\n", ""},
		{"zero", "", "unfinished", "n\n", "incomplete_rotated_line"},
		{"tail-only", "old\n", "unfinished", "old\nn\n", "incomplete_rotated_line"},
		{"below", "old\n", "unfinished", "n\n", "incomplete_rotated_line"},
		{"boundary", "old\n", "unfinished", "old\n", "incomplete_rotated_line"},
		{"oversize-zero", "", strings.Repeat("x", 70000), "", "incomplete_rotated_line"},
		{"oversize-below", "old\n", strings.Repeat("x", 70000), "n\n", "incomplete_rotated_line"},
		{"oversize-boundary", "old\n", strings.Repeat("x", 70000), "old\n", "incomplete_rotated_line"},
		{"rewrite", "old\n", "frag", "first\nsecond\n", "copytruncate_rewrite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			path, dbpath := filepath.Join(dir, "app"), filepath.Join(dir, "queue.db")
			q, finish := openQueue(t, dbpath)
			defer finish()
			src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
			defer src.Close()
			c := LogCollector{host: "vm", store: q}
			read := func() {
				t.Helper()
				if err := c.read(ctx, src); err != nil {
					t.Fatal(err)
				}
			}
			writeLogFile(t, path, tc.prefix)
			read()
			key := "vm\x00app\x00" + path
			p, err := q.Position(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			writeLogFile(t, path, tc.prefix+tc.fragment)
			read()
			writeLogFile(t, path, tc.replacement)
			for range 4 {
				read()
			}
			pos, err := q.Position(ctx, key)
			if err != nil || pos.Generation == p.Generation || pos.Offset != int64(len(tc.replacement)) {
				t.Fatal(pos, err)
			}
			st, err := q.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if st.Skips != 0 {
					t.Fatal(st)
				}
				assertLogMessages(t, q, "n")
				return
			}
			db := inspectQueue(t, dbpath)
			var n int
			err = db.QueryRow("SELECT count(*) FROM skips WHERE source=? AND generation=? AND start=? AND end=start AND reason=?", key, p.Generation, p.Offset, tc.reason).Scan(&n)
			if err != nil || st.Skips != 1 || n != 1 {
				t.Fatal(st, n, err)
			}
			switch tc.replacement {
			case "n\n", "old\nn\n":
				assertLogMessages(t, q, "n")
			case "first\nsecond\n":
				assertLogMessages(t, q, "first", "second")
			default:
				assertLogMessages(t, q)
				src.Close()
				// The next actual skip must be able to start at the same byte.
				writeLogFile(t, path, tc.prefix+strings.Repeat("z", 65537)+"\nnext\n")
				read()
				read()
				assertLogMessages(t, q, "next")
				err = db.QueryRow("SELECT count(*) FROM skips WHERE generation=? AND start=? AND end=start+65538 AND reason='line_too_large'", pos.Generation, pos.Offset).Scan(&n)
				if err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
		})
	}
}

func TestRotationUnverifiedLine(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "app")
	q, finish := openQueue(t, ":memory:")
	defer finish()
	src := logtail.NewCursorReader("vm", path, "app", q, sampleID)
	defer src.Close()
	writeLogFile(t, path, "")
	var got []string
	read := func() {
		err := src.ReadNew(ctx, func(l logtail.Line) error {
			got = append(got, l.Message())
			if len(got) == 1 {
				writeLogFile(t, path, "n\n")
			}
			return q.Append(ctx, "log data", sampleID(), []byte("{}"), &l.Boundary, l.End)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	read()
	writeLogFile(t, path, "first\nprefetched\n")
	for range 4 {
		read()
	}
	st, err := q.Status(ctx)
	if err != nil || st.Skips != 0 || strings.Join(got, ",") != "first,n" {
		t.Fatal(got, st, err)
	}
}
