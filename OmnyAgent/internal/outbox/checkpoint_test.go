//go:build cgo

package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestIS8CheckpointAtomicity(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "state.db")
	s := localStore(t, file)
	exec := func(stmt string) {
		t.Helper()
		if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	fail := "CREATE TEMP TRIGGER fail_window BEFORE INSERT ON cursor_fingerprint BEGIN SELECT RAISE(ABORT,'window'); END"
	p := Position{"app", "g", 4}
	d := sha256.Sum256([]byte("old\n"))
	exec(fail)
	if s.Initialize(ctx, p, d, true) == nil {
		t.Fatal("expected initialization failure")
	}
	if _, err := s.Position(ctx, p.Source); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	exec("DROP TRIGGER fail_window")
	if err := s.Initialize(ctx, p, d, true); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Initialize(ctx, p, d, true), errStale) {
		t.Fatal("second initialization")
	}
	now := time.Unix(100, 33)
	raw := sha256.Sum256([]byte("x\n"))
	if err := s.RememberLogTime(ctx, p, Observation{now, 2, raw}); err != nil {
		t.Fatal(err)
	}
	exec(fail)
	boundary := LogBoundary{From: p, Window: sha256.Sum256([]byte("old\nx\n"))}
	put := func(id string) error { return s.Append(ctx, "log data", id, []byte("{}"), &boundary, 6) }
	if put("bad") == nil || s.Advance(ctx, p, boundary.At(6), boundary.Window, "line_too_large") == nil {
		t.Fatal("failed transaction succeeded")
	}
	s.Close()
	s = localStore(t, file)
	if got, v, e := s.Checkpoint(ctx, p.Source); e != nil || got != p || v == nil || *v != d {
		t.Fatal(got, v, e)
	}
	if o, e := s.Deferred(ctx, p); e != nil || o.Digest != raw || !o.Time.Equal(now) {
		t.Fatal(o, e)
	}
	if st := checkUsage(t, s); st.Skips != 0 || st.Logs != 0 || st.Bytes != 0 {
		t.Fatal(st)
	}
	var n int
	if err := s.conn.QueryRowContext(ctx, "SELECT count(*) FROM log_ranges").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	results := make(chan error, 2)
	for _, id := range []string{"a", "b"} {
		go func() { results <- put(id) }()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	if !errors.Is(s.Advance(ctx, p, boundary.At(6), boundary.Window, "line_too_large"), errStale) {
		t.Fatal("stale skip")
	}
	if st := checkUsage(t, s); st.Logs != 1 || st.Skips != 0 || st.Bytes != 2 {
		t.Fatal(st)
	}
	if got, v, e := s.Checkpoint(ctx, p.Source); e != nil || got.Offset != 6 || v == nil || *v != boundary.Window {
		t.Fatal(got, v, e)
	}
	if _, e := s.Deferred(ctx, p); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
}

func TestIS8LegacyAndCorruptWindow(t *testing.T) {
	s := localStore(t, ":memory:")
	ctx := t.Context()
	exec := func(stmt string) {
		t.Helper()
		if _, err := s.conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO cursor VALUES('app','g',4)")
	exec("INSERT INTO deferred_log_time VALUES('app','g',4,17,99)")
	p, v, e := s.Checkpoint(ctx, "app")
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	d := sha256.Sum256([]byte("old\n"))
	if e = s.Initialize(ctx, p, d, false); e != nil {
		t.Fatal(e)
	}
	if o, e := s.Deferred(ctx, p); e != nil || !o.Time.Equal(time.Unix(17, 99)) {
		t.Fatal(o, e)
	}
	for _, change := range []string{"version=2", "version=1,length=5", "length=4,digest=x'00'"} {
		exec("UPDATE cursor_fingerprint SET " + change)
		if _, _, e = s.Checkpoint(ctx, "app"); e == nil {
			t.Fatal(change)
		}
	}
	exec("UPDATE cursor SET position=7")
	if got, d, e := s.Checkpoint(ctx, "app"); e != nil || d != nil || got.Offset != 7 {
		t.Fatal(got, d, e)
	}
	if !errors.Is(s.Initialize(ctx, p, d, false), errStale) {
		t.Fatal("stale bootstrap")
	}
}

func TestIS8LockedDatabase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "queue.db")
	s := localStore(t, file)
	ctx := t.Context()
	p := Position{"app", "g", 0}
	if err := s.Initialize(ctx, p, sha256.Sum256(nil), true); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM attempts"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.conn.ExecContext(ctx, "PRAGMA busy_timeout=60"); err != nil {
		t.Fatal(err)
	}
	line := LogBoundary{From: p, Window: sha256.Sum256([]byte("a\n"))}
	put := func(ctx context.Context) error { return s.Append(ctx, "log data", "one", []byte("{}"), &line, 2) }
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err = put(short); err == nil {
		t.Fatal("write despite lock")
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = localStore(t, file)
	if got, d, e := s.Checkpoint(ctx, "app"); e != nil || got != p || d == nil || *d != sha256.Sum256(nil) {
		t.Fatal(got, d, e)
	}
	if err = put(ctx); err != nil {
		t.Fatal(err)
	}
	var result string
	if err = s.conn.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatal(result, err)
	}
	if st := checkUsage(t, s); st.Logs != 1 {
		t.Fatal(st)
	}
}

func TestRotationRetainedBoundary(t *testing.T) {
	ctx := t.Context()
	s := localStore(t, ":memory:")
	from := Position{"app", "original", 4}
	d := sha256.Sum256([]byte("old\n"))
	if err := s.Initialize(ctx, from, d, true); err != nil {
		t.Fatal(err)
	}
	next := Position{"app", "new", 4}
	advance := func(to Position, digest Digest) error {
		return s.Advance(ctx, from, to, digest, "incomplete_rotated_line")
	}
	if err := advance(next, sha256.Sum256([]byte("new\n"))); !errors.Is(err, errStale) {
		t.Fatal(err)
	}
	wrong := next
	wrong.Offset++
	if err := advance(wrong, d); !errors.Is(err, errStale) {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, "CREATE TEMP TRIGGER fail_skip BEFORE INSERT ON skips BEGIN SELECT RAISE(ABORT,'skip'); END"); err != nil {
		t.Fatal(err)
	}
	if err := advance(next, d); err == nil || errors.Is(err, errStale) {
		t.Fatal(err)
	}
	if got, w, err := s.Checkpoint(ctx, from.Source); err != nil || got != from || w == nil || *w != d {
		t.Fatal(got, w, err)
	}
	if _, err := s.conn.ExecContext(ctx, "DROP TRIGGER fail_skip"); err != nil {
		t.Fatal(err)
	}
	if err := advance(next, d); err != nil {
		t.Fatal(err)
	}
	if got, w, err := s.Checkpoint(ctx, from.Source); err != nil || got != next || w == nil || *w != d {
		t.Fatal(got, w, err)
	}
	if st, err := s.Status(ctx); err != nil || st.Skips != 1 {
		t.Fatal(st, err)
	}
}

func TestIS67SuccessorCheckpoint(t *testing.T) {
	ctx := t.Context()
	s := localStore(t, filepath.Join(t.TempDir(), "state.db"))
	p := Position{Source: "app", Generation: "old"}
	w := sha256.Sum256(nil)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.Initialize(ctx, p, w, true))
	check(s.RememberSuccessors(ctx, p, []string{"1/2/", "1/3/"}))
	rewrite := Position{Source: p.Source, Generation: "rewritten"}
	check(s.Rewrite(ctx, p, rewrite, w, "copytruncate_rewrite"))
	if err := s.RememberSuccessors(ctx, p, []string{"stale"}); !errors.Is(err, errStale) {
		t.Fatal(err)
	}
	next := Position{Source: p.Source, Generation: "new"}
	execSQL(t, s, "CREATE TEMP TRIGGER fail_transition BEFORE INSERT ON skips BEGIN SELECT RAISE(ABORT,'rollback'); END")
	if err := s.Advance(ctx, rewrite, next, w, "rotation_gap"); err == nil {
		t.Fatal("committed failed transition")
	}
	got, err := s.Position(ctx, p.Source)
	if err != nil || got != rewrite {
		t.Fatal(got, err)
	}
	ids, err := s.Successors(ctx, got)
	if err != nil || !ids.Unlinked || len(ids.IDs) != 2 || ids.IDs[0] != "1/2/" || ids.IDs[1] != "1/3/" {
		t.Fatal(ids, err)
	}
	if err := s.Rotate(ctx, rewrite, next, "rotation_gap", []string{"1/3/"}); err == nil {
		t.Fatal("committed failed successor transfer")
	}
	if got, digest, err := s.Checkpoint(ctx, p.Source); err != nil || got != rewrite || digest == nil || *digest != w {
		t.Fatal(got, digest, err)
	}
	saved, err := s.Successors(ctx, rewrite)
	if err != nil || !saved.Unlinked || !slices.Equal(saved.IDs, ids.IDs) {
		t.Fatal(saved, err)
	}
	execSQL(t, s, "DROP TRIGGER fail_transition")
	check(s.Advance(ctx, rewrite, next, w, "rotation_gap"))
	if ids, err := s.Successors(ctx, rewrite); err != nil || len(ids.IDs) != 0 {
		t.Fatal(ids, err)
	}
}

func TestIS67SuccessorMigration(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "state.db")
	s := localStore(t, file)
	a := Position{Source: "app", Generation: "A", Offset: 2}
	b := Position{Source: a.Source, Generation: "B"}
	if err := s.Initialize(ctx, a, sha256.Sum256([]byte("A\n")), true); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, "DROP TABLE log_successors")
	execSQL(t, s, "CREATE TABLE log_successors(source TEXT PRIMARY KEY,generation TEXT NOT NULL,identities BLOB NOT NULL) WITHOUT ROWID")
	execSQL(t, s, "INSERT INTO log_successors VALUES (?,?,?)", a.Source, a.Generation, []byte(`["B","C"]`))
	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = localStore(t, file)
	}
	check := func(p Position, unlinked bool, want ...string) {
		t.Helper()
		got, err := s.Successors(ctx, p)
		if err != nil || got.Unlinked != unlinked || !slices.Equal(got.IDs, want) {
			t.Fatal(p, got, err)
		}
	}
	reopen()
	check(a, true, "B", "C")
	if err := s.Rotate(ctx, a, b, "", []string{"C"}); err != nil {
		t.Fatal(err)
	}
	reopen()
	check(a, false)
	check(b, false, "C")
	if err := s.Rotate(ctx, a, b, "", []string{"stale"}); !errors.Is(err, errStale) {
		t.Fatal(err)
	}
	check(b, false, "C")
	// A writer using the earlier three-column statement still records an unlink.
	execSQL(t, s, "INSERT OR REPLACE INTO log_successors(source,generation,identities) VALUES (?,?,?)", b.Source, b.Generation, []byte(`["C","D"]`))
	check(b, true, "C", "D")
}
