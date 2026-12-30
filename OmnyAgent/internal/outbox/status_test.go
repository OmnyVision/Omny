//go:build cgo

package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"omny.dev/pkg/protocol"
)

func statusQueue(t *testing.T, path string, limit int64) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	q, err := Open(t.Context(), db, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := q.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			t.Error(err)
		}
	})
	return q
}

func readStatus(t *testing.T, q *Store) Status {
	t.Helper()
	st, err := q.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return st
}
func TestIS11MixedACK(t *testing.T) {
	for _, kind := range []string{"agent data", "log data"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			file := filepath.Join(t.TempDir(), "queue.db")
			q := statusQueue(t, file, 128)
			if err := q.Save(ctx, "last_success", []byte("1729")); err != nil {
				t.Fatal(err)
			}
			other := "log data"
			if kind == other {
				other = "agent data"
			}
			var sent []Record
			for i, k := range []string{kind, other, other, kind, kind} {
				id := fmt.Sprint(i)
				if err := q.Append(ctx, k, id, []byte(`{"clock":1}`), nil, 0); err != nil {
					t.Fatal(err)
				}
				sent = append(sent, Record{ID: id})
			}
			if err := q.Attempt(ctx, sent); err != nil {
				t.Fatal(err)
			}
			if err := q.Close(); err != nil {
				t.Fatal(err)
			}
			q = statusQueue(t, file, 48)
			st := readStatus(t, q)
			if st.LastSuccess != 1729 || st.Metrics.ACK != nil || st.LogStream.ACK != nil || !st.OverQueueLimit || st.Bytes != 55 {
				t.Fatal(st)
			}
			if q.Bind(ctx, "srv", "host", false) == nil || q.Bind(ctx, "srv", "host", true) != nil || q.Bind(ctx, "other", "host", true) == nil {
				t.Fatal("recipient")
			}
			ack := protocol.InfoResponse{Response: "success", BatchID: "batch"}
			if err := q.Apply(ctx, "batch", sent, ack); err != nil || readStatus(t, q).LastSuccess != 1729 {
				t.Fatal(err)
			}
			ack.Results = []protocol.SampleResult{{SampleID: "2", Status: "rejected", Reason: fmt.Sprintf("%050d", 1)}, {SampleID: "0", Status: "stored"}, {SampleID: "1", Status: "retry"}, {SampleID: "3"}}
			n, err := q.ApplyDelivery(ctx, "batch", sent, ack, time.Now().Add(-10*time.Millisecond))
			st = readStatus(t, q)
			if err != nil || n != 2 || st.RejectedOverflow != 1 || st.Bytes != 33 || st.LastSuccess <= 1729 || st.Latency == nil || *st.Latency < 10 {
				t.Fatal(st, err)
			}
			if err := q.Close(); err != nil {
				t.Fatal(err)
			}
			q = statusQueue(t, file, 128)
			re := readStatus(t, q)
			yes, no := re.Metrics, re.LogStream
			if kind == "log data" {
				yes, no = no, yes
			}
			if yes.ACK == nil || *yes.ACK != st.LastSuccess || no.ACK != nil || re.Latency != nil || yes.Count != 2 || no.Count != 1 {
				t.Fatal(re)
			}
		})
	}
}

func TestIS11Rollback(t *testing.T) {
	q := statusQueue(t, ":memory:", 128)
	ctx := t.Context()
	sent := []Record{{ID: "a"}, {ID: "b"}}
	for _, r := range sent {
		if err := q.Append(ctx, "agent data", r.ID, []byte("1"), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Attempt(ctx, sent); err != nil {
		t.Fatal(err)
	}
	for i, bad := range []protocol.SampleResult{{SampleID: "z", Status: "stored"}, {SampleID: "a", Status: "stored"}, {SampleID: "b", Status: "bad"}, {SampleID: "b", Status: "rejected"}, {}, {SampleID: "b", Status: "stored"}} {
		ack := protocol.InfoResponse{Response: "success", BatchID: "ok", Results: []protocol.SampleResult{{SampleID: "a", Status: "stored"}, bad}}
		if i == 4 {
			ack.BatchID = "other"
		}
		if i == 5 {
			if _, err := q.conn.ExecContext(ctx, `CREATE TRIGGER abort_ack BEFORE INSERT ON state WHEN NEW.key='last_success_metrics' BEGIN SELECT RAISE(ABORT,'rollback'); END`); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := q.ApplyDelivery(ctx, "ok", sent, ack, time.Now()); err == nil || n != 0 {
			t.Fatal(i, n, err)
		}
		st := readStatus(t, q)
		var attempts int
		if err := q.conn.QueryRowContext(ctx, "SELECT count(*) FROM attempts JOIN queue USING(id) WHERE payload=cast('1' as blob)").Scan(&attempts); err != nil || attempts != 2 || st.LastSuccess != 0 || st.Latency != nil || st.Bytes != 2 || st.Metrics.Count != 2 || st.Metrics.ACK != nil || q.Releases() != (Releases{}) || len(q.space) != 0 {
			t.Fatal(i, err, attempts, st)
		}
	}
}

func TestIS11HeadQuota(t *testing.T) {
	q := statusQueue(t, ":memory:", 1024)
	ctx := t.Context()
	for i, rec := range []string{`{"clock":4102444800}`, `{"clock":1}`, `{}`} {
		kind := "agent data"
		if i == 2 {
			kind = "log data"
		}
		if err := q.Append(ctx, kind, fmt.Sprint(i), []byte(rec), nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Attempt(ctx, []Record{{ID: "0"}}); err != nil {
		t.Fatal(err)
	}
	st := readStatus(t, q)
	if st.Metrics.Count != 2 || st.Metrics.Head != "0" || *st.Metrics.Age != 0 || st.LogStream.Age != nil || st.Oldest != 0 {
		t.Fatal(st)
	}
	q.SetLogPause("a", ErrLogQuota)
	start := readStatus(t, q).PauseSince
	q.SetLogPause("b", ErrLogQuota)
	q.SetLogPause("a", ErrQueueQuota)
	if st = readStatus(t, q); st.PausedSources != 2 || st.PauseReason != "queue_quota" || st.PauseSince != start {
		t.Fatal(st)
	}
	q.SetLogPause("a", nil)
	if st = readStatus(t, q); st.PauseReason != "log_quota" || st.PausedSources != 1 {
		t.Fatal(st)
	}
}

func TestIS11ConcurrentLoss(t *testing.T) {
	for range 24 {
		q := statusQueue(t, ":memory:", 8)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 8 {
			wg.Go(func() {
				<-start
				for range 100 {
					q.MetricLost()
				}
			})
		}
		q.mu.Lock()
		close(start)
		var first int64
		for range 100 {
			var st Status
			q.Live(&st)
			if (st.Lost == 0) != (st.FirstLoss == 0) || first != 0 && st.FirstLoss != first {
				t.Error(st)
			}
			first = st.FirstLoss
		}
		wg.Wait()
		q.mu.Unlock()
		if st := readStatus(t, q); st.Lost != 800 || st.FirstLoss == 0 {
			t.Fatal(st)
		}
	}
}

func TestIS11ContendedSample(t *testing.T) {
	q := statusQueue(t, ":memory:", 64)
	q.mu.Lock()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := q.Sample(ctx)
	q.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := q.Sample(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ms int
	if err := q.conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&ms); err != nil || ms != 3000 {
		t.Fatal(ms, err)
	}
}

func TestIS11UpgradeAndRollback(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "old.db")
	q := statusQueue(t, file, 1024)
	if err := q.Append(ctx, "agent data", "m", []byte("0"), nil, 0); err != nil {
		t.Fatal(err)
	}
	// An existing dispatch installation must not short-circuit the new DDL.
	execSQL(t, q, "DROP TRIGGER metric_enqueue; DROP TRIGGER metric_remove; DROP INDEX queue_kind_seq; DROP TABLE metric_stats")
	tx, err := beginWrite(ctx, q.conn)
	if err != nil {
		t.Fatal(err)
	}
	if err = initDiagnostics(ctx, tx, 1); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = q.conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name IN ('metric_stats','queue_kind_seq','metric_enqueue','metric_remove')").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	q = statusQueue(t, file, 1024)
	if got := readStatus(t, q); got.Metrics.Count != 1 {
		t.Fatal(got)
	}
	execSQL(t, q, `INSERT OR REPLACE INTO queue_stats VALUES(1,0);
 INSERT INTO queue(id,kind,payload) VALUES('m2','agent data',x'30');
 UPDATE usage SET bytes=2 WHERE bucket='queue'`)
	if got := readStatus(t, q); got.Metrics.Count != 2 || got.Bytes != 2 {
		t.Fatal(got)
	}
	execSQL(t, q, "UPDATE metric_stats SET metrics=77")
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	q = statusQueue(t, file, 1024)
	if got := readStatus(t, q); got.Metrics.Count != 2 {
		t.Fatal(got)
	}
}

func TestIS11CancellationBeforeCommit(t *testing.T) {
	q := statusQueue(t, ":memory:", 128)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := q.Append(ctx, "agent data", "a", []byte("1"), nil, 0); err != nil {
		t.Fatal(err)
	}
	err := q.conn.Raw(func(c any) error {
		return c.(*sqlite3.SQLiteConn).RegisterFunc("cancel_ack", func() int { cancel(); return 1 }, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, q, `CREATE TEMP TRIGGER cancel_delivery AFTER INSERT ON state
		WHEN NEW.key='last_success_metrics' BEGIN SELECT cancel_ack(); END`)
	ack := protocol.InfoResponse{Response: "success", BatchID: "cancel", Results: []protocol.SampleResult{{SampleID: "a", Status: "stored"}}}
	if n, err := q.ApplyDelivery(ctx, "cancel", []Record{{ID: "a"}}, ack, time.Now()); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
	if got := readStatus(t, q); got.Metrics.ACK != nil || got.LastSuccess != 0 || got.Latency != nil || got.Metrics.Count != 1 || q.Releases() != (Releases{}) || len(q.space) != 0 {
		t.Fatal(got)
	}
}
