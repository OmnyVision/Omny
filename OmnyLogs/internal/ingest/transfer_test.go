package ingest

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/pkg/protocol"
)

// The stand stops snapshot workers before these tests. Only the admin
// connection simulates the transfer and observation of the next header.
func transferFixture(t *testing.T, admin *pgxpool.Pool) (*pgxpool.Pool, func(string, ...any), func(string, ...any) int64) {
	t.Helper()
	cfg := admin.Config()
	cfg.ConnConfig.RuntimeParams["role"] = "logs_writer"
	writer, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := admin.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	return writer, exec, scalar
}

const advanceGate = "UPDATE logs_transfer_gate SET paused=true WHERE singleton; UPDATE logs_transfer_gate SET paused=false WHERE singleton"
const observeGate = "UPDATE logs_access SET observed_transfer=(SELECT transfer_epoch FROM logs_transfer_gate WHERE singleton) WHERE singleton"

func TestSynchronousClaimAcrossTransfer(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		conflict, mixed, cold bool
	}{
		{name: "success"},
		{name: "conflict", conflict: true},
		{name: "mixed", conflict: true, mixed: true},
		{name: "cold", cold: true},
		{name: "cold-conflict", conflict: true, cold: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, c, src, server := ownershipFixture(t)
			writer, exec, scalar := transferFixture(t, s.db)
			s.db = writer
			exec(observeGate)
			if tc.cold {
				exec("UPDATE logs_access SET observed_transfer=NULL")
			}
			id := "sync-" + tc.name
			if tc.conflict {
				if _, err := server.Exec(t.Context(), "INSERT INTO sample_owners VALUES($1,'metric')", id); err != nil {
					t.Fatal(err)
				}
			}
			rows := []protocol.LogEntry{logRow(id)}
			if tc.mixed {
				rows = append(rows, logRow("sync-mixed-log"), logRow("sync-cached"))
				if _, err := server.Exec(t.Context(), "INSERT INTO sample_owners VALUES('sync-cached','vm_log')"); err != nil {
					t.Fatal(err)
				}
				exec("INSERT INTO log_claims(sample_id,origin,epoch,transfer_epoch,conflict) SELECT 'sync-cached',origin,epoch,transfer_epoch,false FROM log_claim_scope")
			}
			before := scalar("SELECT transfer_epoch FROM logs_transfer_gate")
			c.after = func() { exec(advanceGate) }
			r := writeRows(t, s, src, rows...)
			if len(r.Results) != len(rows) || len(c.calls) == 0 || slices.Contains(c.calls, "sync-cached") {
				t.Fatal("incomplete decisions", r, c.calls)
			}
			if scalar("SELECT transfer_epoch FROM logs_transfer_gate") != before+2 {
				t.Fatal("missing transfer")
			}
			for _, v := range r.Results {
				if v.Status != "retry" {
					t.Errorf("stale claim: %+v", v)
				}
				for _, table := range []string{"log_receipts", "vm_logs"} {
					if scalar("SELECT count(*) FROM "+table+" WHERE sample_id=$1", v.SampleID) != 0 {
						t.Errorf("stale write in %s", table)
					}
				}
			}
			c.after = nil
			if !tc.cold {
				exec(observeGate)
			}
			for range 2 {
				r = writeRows(t, s, src, rows...)
				if len(r.Results) != len(rows) {
					t.Fatal("incomplete replay", r)
				}
				for i, v := range r.Results {
					want := int64(1)
					if i == 0 && tc.conflict {
						want = 0
						if v.Status != "rejected" || v.Reason != "sample_id_conflict" {
							t.Fatal(v)
						}
					} else if v.Status != "stored" {
						t.Fatal(v)
					}
					for _, table := range []string{"log_receipts", "vm_logs"} {
						if scalar("SELECT count(*) FROM "+table+" WHERE sample_id=$1", v.SampleID) != want {
							t.Fatal(table, v)
						}
					}
				}
				exec(observeGate)
			}
		})
	}
}

func TestClaimQueueQuota(t *testing.T) {
	s, c, _, _ := ownershipFixture(t)
	writer, exec, scalar := transferFixture(t, s.db)
	s.db = writer
	ctx := t.Context()
	exec(observeGate)
	exec("DELETE FROM log_claims")
	key := func() scope {
		t.Helper()
		k, _, err := s.reservations(ctx, []string{"a"})
		if err != nil || k.Origin == "" {
			t.Fatal(k, err)
		}
		return k
	}
	old := key()
	exec(`INSERT INTO log_claims(sample_id,origin,epoch,transfer_epoch,due,lease)
 SELECT CASE WHEN i=1 THEN 'a' ELSE 'fill-'||i END,origin,epoch,transfer_epoch,now()+interval '1 hour',gen_random_uuid()
 FROM log_claim_scope CROSS JOIN generate_series(1,49999) i`)
	if err := s.enqueue(ctx, []string{"a", "z"}, old); err != nil {
		t.Fatal(err)
	}
	if scalar("SELECT count(*) FROM log_claims WHERE sample_id='z'") != 1 {
		t.Fatal("existing key consumed free slot")
	}
	if scalar("SELECT count(*) FROM log_claims WHERE sample_id='a' AND lease IS NOT NULL AND due>now()") != 1 {
		t.Fatal("active lease lost")
	}
	if err := s.enqueue(ctx, []string{"overflow"}, old); !errors.Is(err, errClaimQuota) {
		t.Error("quota not reported")
	}
	if scalar("SELECT count(*) FROM log_claims") != 50000 {
		t.Fatal("unbounded queue")
	}
	// Delay the old lease's RPC response until the key is reclaimed.
	c.after = func() {
		exec(advanceGate)
		exec(observeGate)
		current := key()
		if err := s.enqueue(ctx, []string{"z"}, current); err != nil {
			t.Fatal(err)
		}
		if scalar("SELECT count(*) FROM log_claims JOIN log_claim_scope USING(origin,epoch,transfer_epoch) WHERE sample_id='z' AND lease IS NULL AND due<=now()") != 1 {
			t.Error("full queue prevents reactivation")
		}
	}
	if err := s.resolveClaims(ctx); err != nil {
		t.Fatal(err)
	}
	if scalar("SELECT count(*) FROM log_claims WHERE sample_id='z' AND conflict IS NULL") != 1 {
		t.Fatal("stale response applied")
	}
	c.after = nil
	c.calls = nil
	s2, c2, _, _ := ownershipFixture(t)
	s2.db = writer
	var wg sync.WaitGroup
	for _, replica := range []*Service{s, s2} {
		wg.Go(func() {
			if err := replica.resolveClaims(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if !slices.Equal(append(c.calls, c2.calls...), []string{"z"}) || scalar("SELECT count(*) FROM log_claims WHERE sample_id='z' AND conflict=false") != 1 {
		t.Fatal("lease", c.calls, c2.calls)
	}
	if n := scalar("SELECT count(*) FROM log_claims"); n >= 50000 || n < 48000 {
		t.Fatal("cleanup not bounded", n)
	}
	// Concurrent producers compete for the last slot without overshooting.
	exec("INSERT INTO log_claims(sample_id,origin,epoch,transfer_epoch) SELECT 'extra-'||i,origin,epoch,transfer_epoch FROM log_claim_scope CROSS JOIN generate_series(1,49999-(SELECT count(*) FROM log_claims)) i")
	current := key()
	results := make(chan error, 2)
	start := make(chan struct{})
	for id, replica := range map[string]*Service{"left": s, "right": s2} {
		wg.Go(func() { <-start; results <- replica.enqueue(ctx, []string{id}, current) })
	}
	close(start)
	wg.Wait()
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, errClaimQuota) || b == nil && errors.Is(a, errClaimQuota)) || scalar("SELECT count(*) FROM log_claims") != 50000 {
		t.Fatal("concurrent quota", a, b)
	}
	exec("DELETE FROM log_claims")
}
