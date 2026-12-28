//go:build cgo

package outbox

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"omny.dev/pkg/protocol"
)

func TestIS67ReleaseAfterCommit(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		name := "commit"
		if cancelled {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			s := localStore(t, filepath.Join(t.TempDir(), "queue"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if err := s.Append(ctx, "agent data", "m", []byte("123"), nil, 0); err != nil {
				t.Fatal(err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			err := s.conn.Raw(func(c any) error {
				return c.(*sqlite3.SQLiteConn).RegisterFunc("before_commit", func() int {
					close(entered)
					<-release
					return 0
				}, false)
			})
			if err != nil {
				t.Fatal(err)
			}
			execSQL(t, s, "CREATE TEMP TRIGGER hold AFTER DELETE ON queue BEGIN SELECT before_commit(); END")
			done := make(chan error, 1)
			go func() {
				done <- s.Apply(ctx, "b", []Record{{ID: "m"}}, protocol.InfoResponse{Response: "success", BatchID: "b", Results: []protocol.SampleResult{{SampleID: "m", Status: "stored"}}})
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatal("missed barrier", err)
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("writer stalled")
			}
			if len(s.SpaceAvailable()) != 0 || s.Releases() != (Releases{}) {
				t.Error("uncommitted wake")
			}
			if cancelled {
				cancel()
			}
			close(release)
			if err := <-done; (err != nil) != cancelled {
				t.Fatal(err)
			}
			st := checkUsage(t, s)
			if cancelled {
				if st.Bytes != 3 || len(s.SpaceAvailable()) != 0 || s.Releases() != (Releases{}) {
					t.Fatal(st, s.Releases())
				}
			} else if st.Bytes != 0 || len(s.SpaceAvailable()) != 1 || s.Releases() != (Releases{Queue: 1}) {
				t.Fatal(st, s.Releases())
			}
		})
	}
}

func TestIS67ReleaseKinds(t *testing.T) {
	s := localStore(t, filepath.Join(t.TempDir(), "queue"))
	ctx := t.Context()
	if err := s.Reject(ctx, "agent data", "old", payloadOfSize(1023), "x"); err != nil {
		t.Fatal(err)
	}
	var rows []Record
	for i, id := range []string{"a", "b", "m", "l"} {
		kind := "log data"
		if i == 2 {
			kind = "agent data"
		}
		if err := s.Append(ctx, kind, id, []byte("{}"), nil, 0); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, Record{ID: id})
	}
	apply := func(results ...protocol.SampleResult) (int, error) {
		return s.ApplyResults(ctx, "b", rows, protocol.InfoResponse{Response: "success", BatchID: "b", Results: results})
	}
	a := protocol.SampleResult{SampleID: "a", Status: "stored"}
	for _, bad := range []protocol.SampleResult{a, {SampleID: "missing", Status: "stored"}, {SampleID: "b", Status: "wrong"}} {
		if n, err := apply(a, bad); n != 0 || err == nil {
			t.Fatal(n, err)
		}
	}
	if n, err := apply(protocol.SampleResult{SampleID: "b", Status: "retry"}, protocol.SampleResult{SampleID: "l"}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if len(s.SpaceAvailable()) != 0 || s.Releases() != (Releases{}) || checkUsage(t, s).Bytes != 8 {
		t.Fatal(s.Releases())
	}
	if n, err := apply(a, protocol.SampleResult{SampleID: "b", Status: "retry"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := apply(protocol.SampleResult{SampleID: "m", Status: "stored"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if len(s.SpaceAvailable()) != 1 || s.Releases() != (Releases{Queue: 2, Logs: 1}) {
		t.Fatal(s.Releases())
	}
	<-s.SpaceAvailable()
	if n, err := apply(protocol.SampleResult{SampleID: "l", Status: "rejected", Reason: "bad"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	st := checkUsage(t, s)
	if st.RejectedOverflow != 1 || st.Logs != 1 || len(s.SpaceAvailable()) != 1 || s.Releases() != (Releases{Queue: 3, Logs: 2}) {
		t.Fatal(s.Releases(), st)
	}
}
