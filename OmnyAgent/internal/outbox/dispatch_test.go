//go:build cgo

package outbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
)

func TestIS10DispatchOrder(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "queue.db")
	s := localStore(t, path)
	a := "ol1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 32) + ":"
	b := a[:37] + strings.Repeat("c", 32) + ":"
	ids := []string{a + strings.Repeat("1", 64), "first", b + strings.Repeat("2", 64), a + strings.Repeat("3", 64), "last", a + strings.Repeat("X", 64)}
	for i, id := range ids {
		execSQL(t, s, "INSERT INTO queue(id,kind,payload) VALUES(?,'log data',?)", id, fmt.Sprintf("[%d]", i))
	}
	for _, i := range []int{0, 1, 2, 3} {
		execSQL(t, s, "INSERT INTO attempts VALUES(?,2,?)", ids[i], 1000+i)
	}
	if found, err := s.HasExtendedLogs(ctx); err != nil || !found {
		t.Fatal(found, err)
	}
	for round := 0; round < 2; round++ {
		for _, ms := range []int64{999, 1000, 1001, 1003, 2000, 980} {
			for _, allowed := range []string{"", a, b, a[:69]} {
				var want []string
				for i, id := range ids {
					ns, valid := protocol.ParseLogID(id)
					if valid && (ns.Installation == "" || len(allowed) == 70 && strings.HasPrefix(id, allowed)) && (i >= 4 || int64(1000+i) <= ms) {
						want = append(want, id)
					}
				}
				for _, budget := range []int{3, 6, 7, 100} {
					batch, err := s.selectBatch(ctx, "log data", budget, allowed, true, time.UnixMilli(ms))
					n := min(len(want), (budget+1)/4)
					if err != nil || len(batch.Records) != n || (batch.Stop == ByteLimit) != (n < len(want)) {
						t.Fatalf("ms=%d budget=%d got %+v want %v: %v", ms, budget, batch, want[:n], err)
					}
					for i, r := range batch.Records {
						if r.ID != want[i] {
							t.Fatal(i, r.ID, want)
						}
					}
				}
			}
		}
		if round == 0 {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = localStore(t, path)
		}
	}
	execSQL(t, s, "DELETE FROM queue; DELETE FROM attempts")
	if err := s.Append(ctx, "agent data", "reused", []byte("{}"), nil, 0); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Pending(ctx, "agent data", 2); err != nil || len(rows) != 1 || rows[0].ID != "reused" || scalar(t, s, "SELECT seq FROM dispatch") != 1 {
		t.Fatal(rows, err)
	}
	if _, err := s.Pending(ctx, "agent data", 1); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatal(err)
	}
}

func TestIS10CommittedProgress(t *testing.T) {
	ctx := t.Context()
	s := localStore(t, ":memory:")
	for i, id := range []string{"a", "b", "c", "d", "e", "f"} {
		if err := s.Append(ctx, "log data", id, []byte("{}"), nil, 0); err != nil {
			t.Fatal(err)
		}
		execSQL(t, s, "INSERT INTO log_ranges VALUES(?,'src','gen',?,?)", id, i, i+1)
	}
	rows, err := s.PendingLogs(ctx, 256, "")
	if err != nil || len(rows) != 6 {
		t.Fatal(rows, err)
	}
	if err = s.Attempt(ctx, rows); err != nil {
		t.Fatal(err)
	}
	before := checkUsage(t, s)
	stored := protocol.SampleResult{SampleID: "b", Status: "stored"}
	ack := protocol.InfoResponse{Response: "success", BatchID: "ack"}
	for _, bad := range []protocol.SampleResult{stored, {SampleID: "missing", Status: "stored"}, {SampleID: "a", Status: "unknown"}, {SampleID: "a", Status: "rejected"}} {
		ack.Results = []protocol.SampleResult{stored, bad}
		if n, err := s.ApplyResults(ctx, "ack", rows, ack); err == nil || n != 0 {
			t.Fatal(n, err)
		}
		if st := checkUsage(t, s); st.Bytes != before.Bytes || st.Logs != 6 || st.LastSuccess != 0 || scalar(t, s, "SELECT count(*) FROM attempts") != 6 || scalar(t, s, "SELECT count(*) FROM log_ranges") != 6 {
			t.Fatal(st)
		}
	}
	ack.Results = []protocol.SampleResult{{SampleID: "f", Status: "retry"}, {SampleID: "d"}, {SampleID: "c", Status: "rejected", Reason: "нет"}, stored, {SampleID: "a", Status: "rejected", Reason: strings.Repeat("x", 1024)}}
	if n, err := s.ApplyResults(ctx, "old", rows, ack); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	execSQL(t, s, "CREATE TRIGGER stop_delete BEFORE DELETE ON queue WHEN OLD.id='a' BEGIN SELECT RAISE(ABORT,'rollback'); END")
	if n, err := s.ApplyResults(ctx, "ack", rows, ack); err == nil || n != 0 || checkUsage(t, s).Logs != 6 {
		t.Fatal(n, err)
	}
	execSQL(t, s, "DROP TRIGGER stop_delete")
	if n, err := s.ApplyResults(ctx, "ack", rows, ack); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if n, err := s.ApplyResults(ctx, "ack", rows, ack); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	st := checkUsage(t, s)
	if st.Logs != 3 || st.Bytes != 6 || st.RejectedBytes != 8 || st.Rejected["нет"] != 1 || st.RejectedOverflow != 1 || st.LastSuccess == 0 ||
		scalar(t, s, "SELECT count(*) FROM log_ranges WHERE id IN ('c','d','e','f')") != 4 || scalar(t, s, "SELECT count(*) FROM log_ranges") != 4 ||
		scalar(t, s, "SELECT count(*) FROM dispatch WHERE due IS NOT NULL") != 3 {
		t.Fatal(st)
	}
}
