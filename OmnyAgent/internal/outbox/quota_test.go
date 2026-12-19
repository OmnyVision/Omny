//go:build cgo

package outbox

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
)

// Check the cached counters against the actual SQLite rows after a commit or rollback.
func checkUsage(t *testing.T, s *Store) Status {
	t.Helper()
	st, err := s.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var total, logs, rejected int64
	err = s.conn.QueryRowContext(t.Context(), `SELECT coalesce(sum(length(CAST(payload AS BLOB))),0),
		coalesce(sum(length(CAST(payload AS BLOB))) FILTER(WHERE kind='log data'),0),
		(SELECT coalesce(sum(length(CAST(payload AS BLOB))+length(CAST(reason AS BLOB))),0) FROM rejected) FROM queue`).Scan(&total, &logs, &rejected)
	if err != nil || st.Bytes != total || st.LogBytes != logs || st.MetricBytes != total-logs || st.RejectedBytes != rejected || st.MetricBytes < 0 {
		t.Fatal(st, total, logs, rejected, err)
	}
	return st
}
func payloadOfSize(n int64) []byte {
	// Whitespace is part of the serialized JSON payload and counts toward the limit.
	return []byte("0" + strings.Repeat(" ", int(n-1)))
}

func TestQuotaBoundaries(t *testing.T) {
	for _, limit := range []int64{1, 8, 17, 512, 1024, 4096} {
		t.Run(strconv.FormatInt(limit, 10), func(t *testing.T) {
			s := localStore(t, ":memory:")
			s.limit = limit
			reserve := (limit + 3) / 4
			logs := limit - reserve
			appendRow := func(kind, id string, n int64, want error) {
				t.Helper()
				if err := s.Append(t.Context(), kind, id, payloadOfSize(n), nil, 0); !errors.Is(err, want) {
					t.Fatalf("%s: %v, want %v", id, err, want)
				}
				checkUsage(t, s)
			}
			appendRow("log data", "oversize", logs+1, ErrRecordTooLarge)
			appendRow("agent data", "oversize", limit+1, ErrRecordTooLarge)
			if logs > 0 {
				appendRow("log data", "logs", logs, nil)
				appendRow("log data", "one-more", 1, ErrLogQuota)
			}
			appendRow("agent data", "metric", reserve, nil)
			appendRow("agent data", "full", 1, ErrQueueQuota)
			fresh := localStore(t, ":memory:")
			fresh.limit = limit
			if err := fresh.Append(t.Context(), "agent data", "all", payloadOfSize(limit), nil, 0); err != nil {
				t.Fatal(err)
			}
			checkUsage(t, fresh)
		})
	}
	s := localStore(t, ":memory:")
	s.limit = 4096
	for _, r := range []struct {
		kind, id string
		data     []byte
	}{
		{"agent data", "m", payloadOfSize(1500)}, {"log data", "l", payloadOfSize(2400)}, {"log data", "unicode", []byte(`"журнал"`)},
	} {
		if err := s.Append(t.Context(), r.kind, r.id, r.data, nil, 0); err != nil {
			t.Fatal(err)
		}
		checkUsage(t, s)
	}
	s.limit = math.MaxInt64
	if s.logLimit() != math.MaxInt64-(math.MaxInt64/4+1) {
		t.Fatal(s.logLimit())
	}
}

func TestQuotaAppendRollback(t *testing.T) {
	s := localStore(t, ":memory:")
	ctx := t.Context()
	p := Position{"app", "g", 0}
	if err := s.Initialize(ctx, p, sha256.Sum256(nil), true); err != nil {
		t.Fatal(err)
	}
	call := func(id string, from Position, data []byte) error {
		return s.Append(ctx, "log data", id, data, &LogBoundary{From: from}, from.Offset+1)
	}
	if err := call("a", p, payloadOfSize(500)); err != nil {
		t.Fatal(err)
	}
	next := p
	next.Offset = 1
	stale := next
	stale.Generation = "stale"
	for _, c := range []struct {
		id   string
		pos  Position
		size int64
		want error
	}{
		{"over", next, 300, ErrLogQuota}, {"a", next, 2, nil}, {"range", p, 2, nil}, {"cursor", stale, 2, nil}, {"trigger", next, 2, nil},
	} {
		if c.id == "trigger" {
			if _, err := s.conn.ExecContext(ctx, "CREATE TEMP TRIGGER fail_cursor BEFORE UPDATE ON cursor BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
				t.Fatal(err)
			}
		}
		err := call(c.id, c.pos, payloadOfSize(c.size))
		if err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Fatalf("%s: %v", c.id, err)
		}
		got, err := s.Position(ctx, p.Source)
		if got != next || err != nil {
			t.Fatal(got, err)
		}
		var ranges int
		if err := s.conn.QueryRowContext(ctx, "SELECT count(*) FROM log_ranges WHERE id='a' AND start=0 AND end=1 AND (SELECT count(*) FROM log_ranges)=1").Scan(&ranges); err != nil || ranges != 1 {
			t.Fatal(ranges, err)
		}
		if st := checkUsage(t, s); st.Bytes != 500 || st.Logs != 1 {
			t.Fatal(st)
		}
	}
}

func TestQuotaApplyRollback(t *testing.T) {
	s := localStore(t, ":memory:")
	ctx := t.Context()
	if err := s.Reject(ctx, "agent data", "old", payloadOfSize(1023), "x"); err != nil {
		t.Fatal(err)
	}
	var sent []Record
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if err := s.Append(ctx, "log data", id, []byte("{}"), nil, 0); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, Record{ID: id})
	}
	stored := protocol.SampleResult{SampleID: "a", Status: "stored"}
	for _, other := range []protocol.SampleResult{{SampleID: "wrong", Status: "stored"}, stored, {SampleID: "b", Status: "invalid"}, {SampleID: "b", Status: "rejected"}} {
		ack := protocol.InfoResponse{Response: "success", BatchID: "ack", Results: []protocol.SampleResult{stored, other}}
		if err := s.Apply(ctx, "ack", sent, ack); err == nil {
			t.Fatal(other)
		}
		if st := checkUsage(t, s); st.LogBytes != 10 || st.LastSuccess != 0 {
			t.Fatal(st)
		}
	}
	ack := protocol.InfoResponse{Response: "success", BatchID: "ack", Results: []protocol.SampleResult{stored, {SampleID: "b", Status: "rejected", Reason: "bad"}, {SampleID: "c", Status: "retry"}, {SampleID: "d"}}}
	if err := s.Apply(ctx, "wrong", sent, ack); err == nil {
		t.Fatal("wrong batch")
	}
	// Fail the second final result after the first has been removed. The
	// receipt, rejection overflow counter and both reservations roll back.
	if _, err := s.conn.ExecContext(ctx, `CREATE TEMP TRIGGER fail_delete BEFORE DELETE ON queue WHEN OLD.id='b'
		BEGIN SELECT RAISE(ABORT,'test'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(ctx, "ack", sent, ack); err == nil {
		t.Fatal("expected SQLite error")
	}
	if st := checkUsage(t, s); st.Logs != 5 || st.LogBytes != 10 || st.LastSuccess != 0 || st.RejectedOverflow != 0 {
		t.Fatal(st)
	}
	if _, err := s.conn.ExecContext(ctx, "DROP TRIGGER fail_delete"); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(ctx, "ack", sent, ack); err != nil {
		t.Fatal(err)
	}
	if st := checkUsage(t, s); st.Logs != 3 || st.Bytes != 6 || st.RejectedOverflow != 1 || st.RejectedBytes != 1024 {
		t.Fatal(st)
	}
	if err := s.Apply(ctx, "ack", sent, ack); err == nil {
		t.Fatal("applied ACK twice")
	}
	checkUsage(t, s)
}

func TestQuotaLegacyRestart(t *testing.T) {
	for _, limit := range []int64{120, 100, 80} {
		t.Run(strconv.FormatInt(limit, 10), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "agent.db")
			db, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			old := localStore(t, path)
			if err := old.Bind(ctx, "srv", "vm", false); err != nil {
				t.Fatal(err)
			}
			// Old binaries stored only the total, including payloads exceeding the new log limit.
			_, err = old.conn.ExecContext(ctx, `DELETE FROM usage WHERE bucket='queue_logs';
				INSERT INTO queue VALUES(17,'old','log data',?), (18,'metric','agent data','0');
				UPDATE usage SET bytes=7 WHERE bucket='queue';
				INSERT INTO log_ranges VALUES('old','app','gen',3,55);
				INSERT INTO cursor VALUES('app','gen',55);
				INSERT INTO attempts VALUES('metric',3,9223372036854775807);
				INSERT INTO rejected VALUES('bad','log data','{}','err');
				UPDATE usage SET bytes=5 WHERE bucket='rejected';
				INSERT INTO state VALUES('schedule/srv/vm','snapshot'),('last_success',1729);`, payloadOfSize(99))
			if err != nil {
				t.Fatal(err)
			}
			old.Close()
			for i := range 2 {
				s, err := Open(ctx, db, limit)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Bind(ctx, "srv", "vm", false); err != nil {
					t.Fatal(err)
				}
				st := checkUsage(t, s)
				if st.Bytes != 100 || st.LogBytes != 99 || st.MetricBytes != 1 || st.RejectedBytes != 5 || st.LastSuccess != 1729 || !st.OverLogLimit || st.OverQueueLimit != (limit < 100) {
					t.Fatal(st)
				}
				schedule, err := s.Saved(ctx, "schedule/srv/vm")
				if err != nil || string(schedule) != "snapshot" {
					t.Fatal(string(schedule), err)
				}
				pos, err := s.Position(ctx, "app")
				if err != nil || pos != (Position{"app", "gen", 55}) {
					t.Fatal(pos, err)
				}
				var intact bool
				err = s.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM queue WHERE seq=17 AND id='old')
					AND EXISTS(SELECT 1 FROM log_ranges WHERE id='old' AND start=3 AND end=55)
					AND EXISTS(SELECT 1 FROM attempts WHERE id='metric' AND n=3 AND due=9223372036854775807)`).Scan(&intact)
				if err != nil || !intact {
					t.Fatal("legacy records changed", err)
				}
				if i == 0 {
					s.Close()
					continue
				}
				defer s.Close()
				want := ErrLogQuota
				if limit <= 100 {
					want = ErrQueueQuota
				}
				if err := s.Append(ctx, "log data", "blocked", []byte("0"), nil, 0); !errors.Is(err, want) {
					t.Fatal(err)
				}
				err = s.Append(ctx, "agent data", "ping", []byte("1"), nil, 0)
				if limit > 100 && err != nil || limit <= 100 && !errors.Is(err, ErrQueueQuota) {
					t.Fatal(err)
				}
				rows, err := s.Pending(ctx, "log data", 1024)
				if err != nil || len(rows) != 1 || rows[0].ID != "old" || string(rows[0].Payload) != string(payloadOfSize(99)) {
					t.Fatal(rows, err)
				}
				if err := s.Apply(ctx, "ack", rows, protocol.InfoResponse{Response: "success", BatchID: "ack", Results: []protocol.SampleResult{{SampleID: "old", Status: "stored"}}}); err != nil {
					t.Fatal(err)
				}
				for _, kind := range []string{"log data", "agent data"} {
					if err := s.Append(ctx, kind, kind, []byte("1"), nil, 0); err != nil {
						t.Fatal(err)
					}
				}
				if st := checkUsage(t, s); st.OverLogLimit || st.OverQueueLimit {
					t.Fatal(st)
				}
			}
		})
	}
}

func TestQuotaConcurrentAccess(t *testing.T) {
	s := localStore(t, ":memory:")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	done := make(chan error, 4)
	for _, kind := range []string{"log data", "agent data"} {
		go func() {
			<-start
			for i := range 64 {
				if err := s.Append(ctx, kind, fmt.Sprint(kind, i), []byte("{}"), nil, 0); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	go func() {
		<-start
		for n := 0; n < 128; {
			for _, kind := range []string{"log data", "agent data"} {
				rows, err := s.Pending(ctx, kind, 1024)
				if err != nil {
					done <- err
					return
				}
				if len(rows) == 0 {
					continue
				}
				ack := protocol.InfoResponse{Response: "success", BatchID: "ack"}
				for _, r := range rows {
					ack.Results = append(ack.Results, protocol.SampleResult{SampleID: r.ID, Status: "stored"})
				}
				if err := s.Apply(ctx, "ack", rows, ack); err != nil {
					done <- err
					return
				}
				n += len(rows)
			}
		}
		done <- nil
	}()
	go func() {
		<-start
		for range 64 {
			st, err := s.Status(ctx)
			if err != nil || st.Bytes != st.LogBytes+st.MetricBytes || st.MetricBytes < 0 {
				done <- fmt.Errorf("status %+v: %v", st, err)
				return
			}
		}
		done <- nil
	}()
	close(start)
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if st := checkUsage(t, s); st.Bytes != 0 {
		t.Fatal(st)
	}
}
