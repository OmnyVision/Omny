package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMetricOwnershipFence(t *testing.T) {
	p := trendTestStore(t)
	ctx := t.Context()
	id := "ol1:" + strings.Repeat("0", 32) + ":" + strings.Repeat("1", 32) + ":" + strings.Repeat("2", 64)
	migrationExec(t, p, "INSERT INTO ingest_receipts VALUES ('ol1:legacy','x','{}',2)")
	for _, q := range []string{
		"INSERT INTO sample_owners VALUES ($1,'metric')",
		"INSERT INTO ingest_receipts VALUES ($1,'x','{}',2)",
		"UPDATE ingest_receipts SET sample_id=$1",
		"UPDATE sample_owners SET sample_id=$1",
		"INSERT INTO sample_owners VALUES ('ol1:legacy','vm_log') ON CONFLICT(sample_id) DO UPDATE SET sample_id=$1",
		"UPDATE sample_owners SET kind='vm_log' WHERE sample_id<>$1",
		"DELETE FROM sample_owners WHERE sample_id<>$1",
	} {
		_, err := p.pool.Exec(ctx, q, id)
		var e *pgconn.PgError
		if !errors.As(err, &e) || e.Code != "23514" {
			t.Fatal(q, err)
		}
	}
	out, err := p.CommitSamples(ctx, []Sample{{ID: id}})
	if err != nil || out[0].Status != "rejected" {
		t.Fatal(out, err)
	}
	migrationCheck(t, p, "SELECT count(*)=1 AND min(kind)='metric' FROM sample_owners")
	for _, table := range []string{"ingest_receipts", "ingest_jobs", "history", "history_uint", "history_text", "history_str", "history_log"} {
		migrationCheck(t, p, "SELECT NOT EXISTS(SELECT FROM "+table+" WHERE octet_length(sample_id)>128)")
	}
}

func TestHistoricalIDCollision(t *testing.T) {
	p := emptyTrendTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Replay the real pre-fence schema in an isolated Timescale namespace.
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() >= "00037" || !strings.HasSuffix(entry.Name(), ".up.sql") {
			continue
		}
		data, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		migrationExec(t, p, string(data))
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, `INSERT INTO ingest_receipts VALUES ('ol1:legacy','x','{}',0),
 ('ol1:'||repeat('a',32)||':'||repeat('b',32)||':'||repeat('c',64),'x','{}',0)`); err != nil {
		t.Fatal(err)
	}
	sql, err := migrationsFS.ReadFile("migrations/00037_log_id_ownership.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.pool.Exec(ctx, string(sql)); done <- err }()
	for {
		var blocked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE relation='sample_owners'::regclass AND NOT granted)`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("migration bypassed old writer: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, "SELECT count(*)=2 AND max(octet_length(sample_id))=134 FROM sample_owners")
	expectFence := func(err error) {
		t.Helper()
		var e *pgconn.PgError
		if !errors.As(err, &e) || e.Code != "23514" || e.ConstraintName != "owner_legacy_id" {
			t.Fatalf("expected owner_legacy_id violation, got %v", err)
		}
	}
	_, err = p.pool.Exec(ctx, "ALTER TABLE sample_owners VALIDATE CONSTRAINT owner_legacy_id")
	expectFence(err)
	_, err = p.pool.CopyFrom(ctx, pgx.Identifier{"sample_owners"}, []string{"sample_id", "kind"}, pgx.CopyFromRows([][]any{{strings.Repeat("я", 65), "metric"}}))
	expectFence(err)
}
