//go:build cgo

package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"omny.dev/pkg/protocol"
)

func checkProfile(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Populate a pre-upgrade file without charging fixture construction to Open or Pending.
func profileStore(t testing.TB, kind string, size int, extended bool) *Store {
	t.Helper()
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "agent.db")
	db, err := sql.Open("sqlite3", file)
	checkProfile(t, err)
	t.Cleanup(func() { checkProfile(t, db.Close()) })
	start := time.Now()
	_, err = db.ExecContext(ctx, `
		PRAGMA synchronous=FULL;
		CREATE TABLE queue(seq INTEGER PRIMARY KEY,id TEXT NOT NULL UNIQUE,kind TEXT NOT NULL,payload BLOB NOT NULL);
		CREATE TABLE attempts(id TEXT PRIMARY KEY,n INTEGER NOT NULL,due INTEGER NOT NULL);
		CREATE TABLE state(key TEXT PRIMARY KEY,value BLOB NOT NULL);`)
	checkProfile(t, err)
	owner := `["loopback","vm"]`
	if extended {
		owner = "ol1:" + owner
	}
	_, err = db.ExecContext(ctx, "INSERT INTO state VALUES ('recipient',?)", owner)
	checkProfile(t, err)
	const fixture = `WITH RECURSIVE seq(i) AS (
		SELECT 1 WHERE ?1>0 UNION ALL SELECT i+1 FROM seq WHERE i<?1
	), ids(id) AS (
		SELECT CASE WHEN ?3 THEN printf('ol1:%032x:%032x:%064x',1,2,i)
		            ELSE printf('00000000-0000-4000-8000-%012d',i) END FROM seq
	)
	INSERT INTO queue(id,kind,payload)
	SELECT id,?2,CAST(CASE WHEN ?2='agent data'
		THEN json_object('host','vm','key','agent.ping','value','1','clock',1798000000,'ns',1,'sample_id',id)
		ELSE json_object('host','vm','sample_id',id,'source','app','message','ok','clock',1798000000,'ns',1,'severity','INFO')
	END AS BLOB) FROM ids`
	_, err = db.ExecContext(ctx, fixture, size, kind, extended)
	checkProfile(t, err)
	before, err := os.Stat(file)
	checkProfile(t, err)
	fill := time.Since(start)
	start = time.Now()
	s, err := Open(ctx, db, 256<<20)
	checkProfile(t, err)
	t.Cleanup(func() { checkProfile(t, s.Close()) })
	checkProfile(t, s.Bind(ctx, "loopback", "vm", false))
	open := time.Since(start)
	after, err := os.Stat(file)
	checkProfile(t, err)
	var sync int
	var journal string
	checkProfile(t, s.conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync))
	checkProfile(t, s.conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal))
	if sync != 2 || journal != "delete" {
		t.Fatal(sync, journal)
	}
	t.Logf("kind=%q n=%d extended=%v fill=%s open+bind=%s db=%d->%d %s/FULL", kind, size, extended, fill, open, before.Size(), after.Size(), journal)
	return s
}

func profilePending(t testing.TB, s *Store, kind string, want int) []Record {
	t.Helper()
	var rows []Record
	var err error
	if kind == "log data" {
		rows, err = s.PendingLogs(t.Context(), 1<<20, "")
	} else {
		rows, err = s.Pending(t.Context(), kind, 1<<20)
	}
	checkProfile(t, err)
	if len(rows) != want {
		t.Fatalf("%s got %d records, want %d", kind, len(rows), want)
	}
	return rows
}

func BenchmarkIS10Queue(b *testing.B) {
	s := profileStore(b, "agent data", 10000, false)
	b.Run("metric", func(b *testing.B) {
		for b.Loop() {
			profilePending(b, s, "agent data", 256)
		}
	})
	b.Run("no_log", func(b *testing.B) {
		for b.Loop() {
			profilePending(b, s, "log data", 0)
		}
	})
	b.Run("status", func(b *testing.B) {
		for b.Loop() {
			st, err := s.Status(b.Context())
			if err != nil || st.Logs != 0 || st.MetricBytes != 1210000 {
				b.Fatal(st, err)
			}
		}
	})
}

type profileSamples []time.Duration

func (xs profileSamples) report(t *testing.T, name string) {
	t.Helper()
	slices.Sort(xs)
	p := func(n int) time.Duration { return xs[(len(xs)*n-1)/100] }
	t.Logf("%s n=%d p50=%s p95=%s p99=%s", name, len(xs), p(50), p(95), p(99))
}

func profileRead(t *testing.T, name string, n int, fn func()) {
	fn()
	times := make(profileSamples, n)
	for i := range times {
		start := time.Now()
		fn()
		times[i] = time.Since(start)
	}
	times.report(t, name)
}

// OMNY_SQLITE_PROFILE=full uses the large file-backed fixtures. The smoke run
// exercises the same paths with smaller queues and fewer observations.
func TestIS10SQLiteProfile(t *testing.T) {
	full := os.Getenv("OMNY_SQLITE_PROFILE") == "full"
	version, _, _ := sqlite3.Version()
	t.Log("SQLite", version, "full", full)
	sizes, samplesPerRead := []int{1000}, 5
	if full {
		sizes, samplesPerRead = []int{1000, 100000, 300000}, 21
	}
	ctx := t.Context()
	for _, kind := range []string{"agent data", "log data"} {
		for _, n := range sizes {
			t.Run(fmt.Sprintf("%s/%d", kind, n), func(t *testing.T) {
				s := profileStore(t, kind, n, false)
				other, logs := "log data", 0
				if kind == "log data" {
					other, logs = "agent data", n
				}
				profileRead(t, "absent", samplesPerRead, func() { profilePending(t, s, other, 0) })
				profileRead(t, "present", samplesPerRead, func() { profilePending(t, s, kind, 256) })
				profileRead(t, "status", samplesPerRead, func() {
					st, e := s.Status(ctx)
					if e != nil || st.Logs != int64(logs) || st.Bytes <= 0 {
						t.Fatal(st, e)
					}
				})
				_, e := s.conn.ExecContext(ctx, "INSERT INTO attempts SELECT id,7,9223372036854775807 FROM queue")
				checkProfile(t, e)
				profileRead(t, "deferred", samplesPerRead, func() { profilePending(t, s, kind, 0) })
				_, e = s.conn.ExecContext(ctx, "UPDATE attempts SET due=0 WHERE id=(SELECT id FROM queue ORDER BY seq DESC LIMIT 1)")
				checkProfile(t, e)
				profileRead(t, "last_due", samplesPerRead, func() {
					row := profilePending(t, s, kind, 1)[0]
					if row.ID != fmt.Sprintf("00000000-0000-4000-8000-%012d", n) {
						t.Fatal(row.ID)
					}
				})
				var template string
				checkProfile(t, s.conn.QueryRowContext(ctx, "SELECT CAST(payload AS TEXT) FROM queue WHERE seq=1").Scan(&template))
				var costs profileSamples
				for i := 1; i <= samplesPerRead*5; i++ {
					id := fmt.Sprintf("00000000-0000-4000-8000-%012d", n+i)
					body := []byte(strings.Replace(template, "00000000-0000-4000-8000-000000000001", id, 1))
					start := time.Now()
					err := s.Append(ctx, kind, id, body, nil, 0)
					costs = append(costs, time.Since(start))
					checkProfile(t, err)
				}
				costs.report(t, "append")
				for i, row := range profilePending(t, s, kind, len(costs)+1) {
					if row.ID != fmt.Sprintf("00000000-0000-4000-8000-%012d", n+i) {
						t.Fatal(i, row.ID)
					}
				}
			})
		}
	}
	for _, n := range []int{1, 256, 100000} {
		if !full && n > 256 {
			continue
		}
		t.Run(fmt.Sprintf("blocked/%d", n), func(t *testing.T) {
			s := profileStore(t, "log data", n, true)
			const id = "00000000-0000-4000-8000-000000000001"
			checkProfile(t, s.Append(ctx, "log data", id, []byte(`{"sample_id":"`+id+`","clock":1798000000}`), nil, 0))
			profileRead(t, "UUID", samplesPerRead, func() {
				if row := profilePending(t, s, "log data", 1)[0]; row.ID != id {
					t.Fatal(row.ID)
				}
			})
			found, err := s.HasExtendedLogs(ctx)
			if err != nil || !found {
				t.Fatal(found, err)
			}
		})
	}
}

// A test-only counterfactual for a reader that could submit an entire group.
// It never advances the caller's position or reports a row before Commit.
type groupTiming struct{ lock, sql, commit time.Duration }

func appendGroup(ctx context.Context, s *Store, p Position, records []Record) (groupTiming, error) {
	var d groupTiming
	start := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	d.lock = time.Since(start)
	start = time.Now()
	if err := ctx.Err(); err != nil {
		return d, err
	}
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	for _, r := range records {
		if !json.Valid(r.Payload) {
			return d, errors.New("bad payload")
		}
		n := int64(len(r.Payload))
		if err := reserve(ctx, tx, "queue", n, s.limit, ErrQueueQuota); err != nil {
			return d, err
		}
		if err := reserve(ctx, tx, "queue_logs", n, s.logLimit(), ErrLogQuota); err != nil {
			return d, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO queue(id,kind,payload) VALUES(?,'log data',?)", r.ID, []byte(r.Payload)); err != nil {
			return d, err
		}
		next := p
		next.Offset++
		if _, err := tx.ExecContext(ctx, "INSERT INTO log_ranges VALUES(?,?,?,?,?)", r.ID, p.Source, p.Generation, p.Offset, next.Offset); err != nil {
			return d, err
		}
		if err := moveCursor(ctx, tx, p, next, profileDigest(next.Offset)); err != nil {
			return d, err
		}
		p = next
	}
	d.sql = time.Since(start)
	start = time.Now()
	err = tx.Commit()
	d.commit = time.Since(start)
	return d, err
}

func profileDigest(n int64) Digest {
	return sha256.Sum256([]byte(strings.Repeat("\n", int(min(n, WindowSize)))))
}

func TestIS10CommitGroups(t *testing.T) {
	count := 35
	if os.Getenv("OMNY_SQLITE_PROFILE") == "full" {
		count = 1027
	}
	rows := make([]Record, count)
	for i := range rows {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		rows[i] = Record{ID: id, Payload: []byte(`{"host":"vm","sample_id":"` + id + `","source":"app","message":"","clock":1798000000,"ns":1,"severity":"INFO"}`)}
	}
	ctx := t.Context()
	for _, size := range []int{1, 8, 32} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := profileStore(t, "log data", 0, false)
			p := Position{Source: "app", Generation: "file"}
			checkProfile(t, s.Initialize(ctx, p, profileDigest(0), true))
			bad := slices.Clone(rows[:8])
			bad[4] = bad[0]
			if _, err := appendGroup(ctx, s, p, bad); err == nil {
				t.Fatal("duplicate committed")
			}
			limit := s.limit
			s.limit = int64(len(rows[0].Payload)) * 4
			_, err := appendGroup(ctx, s, p, rows[:8])
			if !errors.Is(err, ErrLogQuota) {
				t.Fatal(err)
			}
			s.limit = limit
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := appendGroup(cancelled, s, p, rows[:8]); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if st := checkUsage(t, s); st.Bytes != 0 {
				t.Fatal(st)
			}
			pos, digest, err := s.Checkpoint(ctx, p.Source)
			if err != nil || pos != p || digest == nil || *digest != profileDigest(0) {
				t.Fatal(pos, digest, err)
			}

			var locks, sqlTimes, commits, appendTimes, attempts, applyTimes profileSamples
			for i := 0; i < count; i += size {
				group := rows[i:min(i+size, count)]
				start := time.Now()
				d, err := appendGroup(ctx, s, p, group)
				appendTimes = append(appendTimes, time.Since(start))
				checkProfile(t, err)
				p.Offset += int64(len(group))
				locks = append(locks, d.lock)
				sqlTimes = append(sqlTimes, d.sql)
				commits = append(commits, d.commit)
			}
			pos, digest, err = s.Checkpoint(ctx, p.Source)
			if err != nil || pos != p || digest == nil || *digest != profileDigest(int64(count)) {
				t.Fatal(pos, digest, err)
			}
			if st := checkUsage(t, s); st.Logs != int64(count) {
				t.Fatal(st)
			}
			var intact int
			checkProfile(t, s.conn.QueryRowContext(ctx, `SELECT count(*) FROM queue q JOIN log_ranges r ON r.id=q.id
                WHERE r.start=q.seq-1 AND r.end=q.seq AND r.source='app' AND r.generation='file'
                  AND q.id=printf('00000000-0000-4000-8000-%012d', r.start)
                  AND json_extract(CAST(q.payload AS TEXT),'$.sample_id')=q.id`).Scan(&intact))
			if intact != count {
				t.Fatalf("valid sample IDs and ranges: %d of %d", intact, count)
			}
			for i := 0; i < count; i += size {
				group := rows[i:min(i+size, count)]
				ack := protocol.InfoResponse{Response: "success", BatchID: "profile"}
				for _, r := range group {
					ack.Results = append(ack.Results, protocol.SampleResult{SampleID: r.ID, Status: "stored"})
				}
				start := time.Now()
				err := s.Attempt(ctx, group)
				attempts = append(attempts, time.Since(start))
				checkProfile(t, err)
				start = time.Now()
				err = s.Apply(ctx, "profile", group, ack)
				applyTimes = append(applyTimes, time.Since(start))
				checkProfile(t, err)
			}
			var residue int
			checkProfile(t, s.conn.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM log_ranges)+(SELECT count(*) FROM attempts)+(SELECT count(*) FROM queue)`).Scan(&residue))
			if st := checkUsage(t, s); residue != 0 || st.Bytes != 0 {
				t.Fatal(residue, st)
			}
			appendTimes.report(t, "group")
			locks.report(t, "uncontended_lock")
			sqlTimes.report(t, "sql")
			commits.report(t, "commit")
			attempts.report(t, "attempt")
			applyTimes.report(t, "apply")
			var total time.Duration
			for _, d := range appendTimes {
				total += d
			}
			t.Logf("rows=%d groups=%d total=%s per_row=%s first_row_wait_at_300_per_s=%s", count, len(appendTimes), total, total/time.Duration(count), time.Duration(size-1)*time.Second/300)
		})
	}
}
