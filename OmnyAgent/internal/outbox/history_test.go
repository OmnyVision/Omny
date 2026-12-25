//go:build cgo

package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

func execSQL(t *testing.T, s *Store, statement string, args ...any) {
	t.Helper()
	if _, err := s.conn.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func scalar(t *testing.T, s *Store, query string) int64 {
	t.Helper()
	var n int64
	if err := s.conn.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func checkIntegrity(t *testing.T, s *Store) {
	t.Helper()
	var result string
	if err := s.conn.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatal(result, err)
	}
}

func TestIS10HistoryRecovery(t *testing.T) {
	ctx := t.Context()
	if path := os.Getenv("OMNY_TEST_HISTORY_CHILD"); path != "" {
		s := localStore(t, path)
		// Crash inside a real transaction after SQLite has written the counter.
		if os.Getenv("OMNY_TEST_HISTORY_STAGE") == "inside" {
			err := s.conn.Raw(func(c any) error {
				return c.(*sqlite3.SQLiteConn).RegisterFunc("interrupt_import", func() int { os.Exit(29); return 0 }, false)
			})
			if err != nil {
				t.Fatal(err)
			}
			execSQL(t, s, "CREATE TEMP TRIGGER interrupt BEFORE DELETE ON skips BEGIN SELECT interrupt_import(); END")
		}
		done, err := importSkips(ctx, s.conn, true)
		if err != nil || done {
			t.Fatal(done, err)
		}
		os.Exit(29)
	}
	path := filepath.Join(t.TempDir(), "history.db")
	s := localStore(t, path)
	execSQL(t, s, `DROP TRIGGER count_skip; PRAGMA user_version=0;
 INSERT INTO state VALUES('recipient','ol1:["server","vm"]');
 WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<3072)
 INSERT INTO skips SELECT 'source','g',i,i,CASE WHEN i%2=0 THEN 'rotation_gap' ELSE 'legacy-'||i END FROM seq;`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i, stage := range []string{"inside", "commit", "tail"} {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestIS10HistoryRecovery$")
		cmd.Env = append(os.Environ(), "OMNY_TEST_HISTORY_CHILD="+path, "OMNY_TEST_HISTORY_STAGE="+stage)
		output, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 29 {
			t.Fatalf("%v %s", err, output)
		}
		s = localStore(t, path)
		checkIntegrity(t, s)
		if err := s.Bind(ctx, "wrong", "vm", true); err == nil {
			t.Fatal("owner changed")
		}
		if scalar(t, s, "SELECT count(*) FROM skips") != int64(3072-i*skipLimit) || checkUsage(t, s).Skips != 3072 {
			t.Fatal(stage)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s = localStore(t, path)
	for range 2 {
		if err := s.Bind(ctx, "server", "vm", false); err != nil {
			t.Fatal(err)
		}
		if scalar(t, s, "SELECT min(start) FROM skips") != 2049 || scalar(t, s, "SELECT count(*) FROM skip_totals WHERE n=1536") != 2 || checkUsage(t, s).Skips != 3072 {
			t.Fatal("tail counted incorrectly")
		}
	}
	execSQL(t, s, "PRAGMA user_version=99")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = Open(ctx, db, 1024); !errors.Is(err, errHistoryVersion) || scalar(t, s, "PRAGMA user_version") != 99 {
		t.Fatal(err)
	}
}

func TestIS10HistoryBound(t *testing.T) {
	ctx := t.Context()
	s := localStore(t, filepath.Join(t.TempDir(), "history.db"))
	p := Position{Source: strings.Repeat("x", 700), Generation: strings.Repeat("g", 200)}
	if err := s.Initialize(ctx, p, sha256.Sum256(nil), true); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= skipLimit*3; i++ {
		next := p
		next.Offset++
		if err := s.Advance(ctx, p, next, sha256.Sum256([]byte("window")), strings.Repeat("x", 400)); err != nil {
			t.Fatal(err)
		}
		p = next
	}
	if scalar(t, s, "SELECT count(*) FROM skips WHERE source IS NULL AND generation IS NULL AND reason='other'") != skipLimit || scalar(t, s, "SELECT n FROM skip_totals WHERE reason='other'") != skipLimit*3 {
		t.Fatal("unbounded diagnostics")
	}
	next := p
	next.Offset++
	if err := s.Advance(ctx, p, next, Digest{}, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Position(ctx, p.Source); err != nil || got != next || checkUsage(t, s).Skips != skipLimit*3 {
		t.Fatal(got, err)
	}
	checkIntegrity(t, s)
}

func TestIS10AdvanceFailures(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "atomic.db")
	s := localStore(t, path)
	from := Position{"src", "g", 0}
	d := sha256.Sum256(nil)
	if err := s.Initialize(ctx, from, d, true); err != nil {
		t.Fatal(err)
	}
	obs := Observation{Time: time.Unix(77, 42), Length: 2, Digest: d}
	if err := s.RememberLogTime(ctx, from, obs); err != nil {
		t.Fatal(err)
	}
	next := from
	next.Offset = 2
	advance := func(ctx context.Context) error { return s.Advance(ctx, from, next, d, "rotation_gap") }
	unchanged := func() {
		t.Helper()
		got, w, err := s.Checkpoint(ctx, from.Source)
		if err != nil || got != from || w == nil || *w != d {
			t.Fatal(got, w, err)
		}
		if o, err := s.Deferred(ctx, from); err != nil || o != obs {
			t.Fatal(o, err)
		}
		if checkUsage(t, s).Skips != 0 || scalar(t, s, "SELECT count(*) FROM skips") != 0 {
			t.Fatal("partial skip")
		}
		checkIntegrity(t, s)
	}
	for _, table := range []string{"skips", "cursor_fingerprint", "skip_totals"} {
		execSQL(t, s, "CREATE TEMP TRIGGER fail BEFORE INSERT ON "+table+" BEGIN SELECT RAISE(ABORT,'fault'); END")
		if err := advance(ctx); err == nil {
			t.Fatal(table)
		}
		execSQL(t, s, "DROP TRIGGER fail")
		unchanged()
	}
	execSQL(t, s, "CREATE TEMP TRIGGER ignored BEFORE INSERT ON skips BEGIN SELECT RAISE(IGNORE); END")
	if err := advance(ctx); err == nil {
		t.Fatal("ignored diagnostic")
	}
	execSQL(t, s, "DROP TRIGGER ignored")
	unchanged()
	execSQL(t, s, "PRAGMA busy_timeout=30")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, lock := range []string{"BEGIN IMMEDIATE", "BEGIN"} {
		if _, err = db.Exec(lock + "; SELECT count(*) FROM cursor"); err != nil {
			t.Fatal(err)
		}
		var e sqlite3.Error
		if err = advance(ctx); !errors.As(err, &e) || e.Code != sqlite3.ErrBusy {
			t.Fatal(lock, err)
		}
		if _, err = db.Exec("ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		unchanged()
	}
	execSQL(t, s, `CREATE TABLE pressure(b BLOB);
 CREATE TEMP TRIGGER fill BEFORE INSERT ON skips BEGIN INSERT INTO pressure VALUES(zeroblob(1048576)); END`)
	execSQL(t, s, "PRAGMA max_page_count="+fmt.Sprint(scalar(t, s, "PRAGMA page_count")))
	var e sqlite3.Error
	if err = advance(ctx); !errors.As(err, &e) || e.Code != sqlite3.ErrFull {
		t.Fatal(err)
	}
	execSQL(t, s, "DROP TRIGGER fill; PRAGMA max_page_count=100000")
	unchanged()
	if err = advance(ctx); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(advance(ctx), errStale) || checkUsage(t, s).Skips != 1 {
		t.Fatal("stale cursor advanced")
	}
}

func TestIS10IncompleteHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s := localStore(t, path)
	execSQL(t, s, "INSERT INTO skips VALUES('src','file',1,1,'rotation_gap'); DROP TABLE skip_totals")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if q, err := Open(t.Context(), db, 1024); err == nil {
		q.Close()
		t.Fatal("lost totals were silently reset")
	}
}
