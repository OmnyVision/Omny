//go:build cgo

package logtail

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"omny.dev/agent/internal/outbox"
)

func TestRotationSelectsSurvivingGeneration(t *testing.T) {
	for _, scenario := range []string{"missing intermediate", "rename during open"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "log")
			write := func(path, value string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			rename := func(a, b string) {
				t.Helper()
				if err := os.Rename(a, b); err != nil {
					t.Fatal(err)
				}
			}
			db, err := sql.Open("sqlite3", filepath.Join(dir, "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx := t.Context()
			s, err := outbox.Open(ctx, db, 8192)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			id := 0
			r := NewCursorReader("host", path, "log", s, func() string { id++; return strconv.Itoa(id) })
			defer r.Close()
			var got []string
			read := func() {
				t.Helper()
				err := r.ReadNew(ctx, func(record Line) error {
					line := record.Message()
					got = append(got, line)
					return s.Append(ctx, "log data", line, []byte("{}"), &record.Boundary, record.End)
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			write(path, "")
			read()
			write(path, "A\n")
			read()
			want := []string{"A", "B", "C"}
			wantSkips := int64(1)
			if scenario == "missing intermediate" {
				rename(path, path+".3")
				write(path+".1", "B\n")
				write(path, "C\n")
			} else {
				rename(path, path+".2")
				write(path+".1", "B\n")
				write(path, "C\n")
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				before := r.pos
				err = r.rotate(ctx, info, func(name string) (*os.File, error) {
					rename(path+".2", path+".3")
					rename(path+".1", path+".2")
					rename(path, path+".1")
					write(path, "D\n")
					return openLog(name)
				})
				if err != nil || r.pos != before {
					t.Fatal("cursor moved during rotation", err, r.pos)
				}
				want = append(want, "D")
				wantSkips = 0
			}
			for range 6 {
				read()
			}
			var gaps int
			if err := db.QueryRow("SELECT count(*) FROM skips WHERE reason='rotation_gap' AND start=end").Scan(&gaps); err != nil || int64(gaps) != wantSkips {
				t.Fatal(gaps, err)
			}
			st, err := s.Status(ctx)
			if err != nil || st.Skips != wantSkips || !slices.Equal(got, want) {
				t.Fatal(got, st.Skips, err)
			}
		})
	}
}
