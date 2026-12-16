package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func migrationExec(t *testing.T, p *Postgres, sql string, args ...any) {
	t.Helper()
	if _, err := p.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func migrationCheck(t *testing.T, p *Postgres, sql string) {
	t.Helper()
	var ok bool
	if err := p.pool.QueryRow(t.Context(), sql).Scan(&ok); err != nil || !ok {
		t.Fatalf("%s: got %v, error %v", sql, ok, err)
	}
}

// Recreate the released schema and ledger immediately before 00023, without
// the newly inserted clock migration. Each up file is executed atomically.
func beforeIdempotency(t *testing.T) *Postgres {
	t.Helper()
	p := emptyTrendTestStore(t)
	migrationExec(t, p, `CREATE TABLE schema_migrations(version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`)
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		version, up := strings.CutSuffix(entry.Name(), ".up.sql")
		if !up || version >= "00023" || version == "00012_timescale_clock" {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		migrationExec(t, p, string(sql))
		migrationExec(t, p, "INSERT INTO schema_migrations(version) VALUES ($1)", version)
	}
	return p
}

func TestTimescaleFreshPolicies(t *testing.T) {
	p := trendTestStore(t)
	migrationCheck(t, p, `SELECT count(*)=11 AND bool_and(column_type='bigint'::regtype AND column_name='clock')
		FROM timescaledb_information.dimensions WHERE hypertable_schema=current_schema()`)
	migrationCheck(t, p, `SELECT count(*)=7 AND bool_and(to_regproc(integer_now_func)::oid =
		format('%I.omny_epoch_seconds',current_schema())::regproc::oid)
		FROM timescaledb_information.dimensions WHERE hypertable_schema=current_schema() AND integer_now_func IS NOT NULL`)
	migrationCheck(t, p, `SELECT omny_epoch_seconds()=floor(extract(epoch FROM now()))::bigint`)

	for _, table := range []string{"history", "history_uint", "history_str", "history_text", "history_log", "trends", "trends_uint"} {
		if strings.HasPrefix(table, "history") {
			migrationExec(t, p, "INSERT INTO "+table+"(itemid,clock,value) VALUES(1,3600,'1')")
		} else {
			migrationExec(t, p, "INSERT INTO "+table+"(itemid,clock,value_min,value_avg,value_max) VALUES(1,3600,1,1,1)")
		}
		var job int
		err := p.pool.QueryRow(t.Context(), `SELECT job_id FROM timescaledb_information.jobs
			WHERE hypertable_schema=current_schema() AND hypertable_name=$1 AND proc_name='policy_compression'`, table).Scan(&job)
		if err != nil {
			t.Fatal(err)
		}
		migrationExec(t, p, "CALL run_job($1)", job)
		migrationCheck(t, p, "SELECT count(*)=1 AND bool_and(is_compressed) FROM timescaledb_information.chunks WHERE hypertable_schema=current_schema() AND hypertable_name='"+table+"'")
	}
	migrationCheck(t, p, `SELECT count(*)=7 FROM timescaledb_information.jobs WHERE hypertable_schema=current_schema() AND proc_name='policy_retention'`)
}

func TestTimescaleCompressedUpgrade(t *testing.T) {
	p := beforeIdempotency(t)
	migrationExec(t, p, `CREATE TABLE jobs_before AS SELECT job_id, config, scheduled, schedule_interval
		FROM timescaledb_information.jobs WHERE hypertable_schema=current_schema()`)
	for _, table := range []string{"trends", "trends_uint"} {
		migrationExec(t, p, "INSERT INTO "+table+" VALUES (1,3600,2,1,3,5),(2,7200,1,7,7,7),(1,4000000,1,9,9,9)")
		migrationExec(t, p, "SELECT compress_chunk(c) FROM show_chunks('"+table+"', older_than=>3000000::bigint) c")
	}
	migrationExec(t, p, "ALTER TABLE trends_uint SET (timescaledb.compress_chunk_time_interval='5184000 microseconds')")
	// A conflicting aggregate in the second table must roll back changes to
	// the first, including its compression and all rows.
	migrationExec(t, p, "INSERT INTO trends_uint VALUES (1,4000000,1,99,99,99)")
	err := p.migrate(t.Context())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("expected conflicting legacy keys, got %v", err)
	}
	migrationCheck(t, p, `SELECT count(*)=2 AND sum(value_avg)=108 FROM trends_uint WHERE clock=4000000`)
	migrationCheck(t, p, `SELECT NOT EXISTS(SELECT FROM schema_migrations WHERE version='00023_idempotency')
		AND to_regclass(format('%I.idx_trends_itemid_clock',current_schema())) IS NULL`)
	migrationCheck(t, p, `SELECT count(*)=2 FROM timescaledb_information.chunks
		WHERE hypertable_schema=current_schema() AND hypertable_name IN ('trends','trends_uint') AND is_compressed`)
	// The fixture identifies the extra row. A real operator must reconcile it with a backup.
	migrationExec(t, p, "DELETE FROM trends_uint WHERE itemid=1 AND clock=4000000 AND value_avg=99")
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, `SELECT segmentby='itemid' AND orderby='clock DESC' AND compress_interval_length='5184000'
		FROM timescaledb_information.hypertable_compression_settings WHERE hypertable='trends_uint'::regclass`)
	migrationCheck(t, p, `SELECT count(*)=14 AND bool_and(b.config=j.config AND b.scheduled=j.scheduled AND b.schedule_interval=j.schedule_interval)
		FROM jobs_before b JOIN timescaledb_information.jobs j USING(job_id)`)
	for _, table := range []string{"trends", "trends_uint"} {
		migrationCheck(t, p, "SELECT count(*)=2 AND bool_and(is_compressed=(range_start_integer=0)) FROM timescaledb_information.chunks WHERE hypertable_schema=current_schema() AND hypertable_name='"+table+"'")
		migrationCheck(t, p, "SELECT count(*)=3 AND sum(num)=4 AND sum(value_avg)=19 FROM "+table)
		migrationExec(t, p, "INSERT INTO "+table+"(itemid,clock,num,value_min,value_avg,value_max) VALUES (1,3600,2,1,4,7) ON CONFLICT(itemid,clock) DO UPDATE SET value_avg=excluded.value_avg")
		migrationCheck(t, p, "SELECT count(*)=1 AND min(value_avg)=4 FROM "+table+" WHERE itemid=1 AND clock=3600")
	}
}

func TestTimescaleUpgradePastIdempotency(t *testing.T) {
	p := beforeIdempotency(t)
	// Model an installation that built its unique indexes before enabling compression.
	for _, table := range []string{"trends", "trends_uint"} {
		migrationExec(t, p, "ALTER TABLE "+table+" SET (timescaledb.compress=false)")
		migrationExec(t, p, "CREATE UNIQUE INDEX idx_"+table+"_itemid_clock ON "+table+"(itemid,clock)")
		migrationExec(t, p, "ALTER TABLE "+table+" SET (timescaledb.compress,timescaledb.compress_segmentby='itemid',timescaledb.compress_orderby='clock DESC')")
	}
	migrationExec(t, p, `CREATE UNIQUE INDEX idx_alerts_dedupe_key ON alerts(dedupe_key) WHERE dedupe_key!='';
		INSERT INTO schema_migrations(version) VALUES ('00023_idempotency');
		INSERT INTO trends VALUES (1,3600,1,9,9,9);
		SELECT compress_chunk(c) FROM show_chunks('trends') c;
		CREATE TABLE original_index AS SELECT 'idx_trends_itemid_clock'::regclass::oid AS id`)
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	migrationExec(t, p, "CREATE TABLE first_ledger AS TABLE schema_migrations")
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	migrationCheck(t, p, `SELECT NOT EXISTS(TABLE schema_migrations EXCEPT TABLE first_ledger)
		AND NOT EXISTS(TABLE first_ledger EXCEPT TABLE schema_migrations)
		AND (SELECT id='idx_trends_itemid_clock'::regclass::oid FROM original_index)
		AND (SELECT count(*)=1 AND min(value_avg)=9 FROM trends)
		AND (SELECT count(*)=1 AND bool_and(is_compressed) FROM timescaledb_information.chunks
		     WHERE hypertable_schema=current_schema() AND hypertable_name='trends')
		AND (SELECT count(*)=7 FROM timescaledb_information.dimensions
		     WHERE hypertable_schema=current_schema() AND integer_now_func IS NOT NULL)`)
}
