package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/server/internal/model"
)

// Use an isolated schema in a test database with TimescaleDB already installed.
func trendTestStore(t *testing.T) *Postgres {
	t.Helper()
	p := emptyTrendTestStore(t)
	if err := p.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p
}

func emptyTrendTestStore(t *testing.T) *Postgres {
	t.Helper()
	dsn := os.Getenv("OMNY_TREND_TEST_DSN")
	if dsn == "" {
		t.Skip("set OMNY_TREND_TEST_DSN to a test TimescaleDB")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(context.Background()) })
	var installed bool
	if err = admin.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_extension WHERE extname='timescaledb')").Scan(&installed); err != nil || !installed {
		t.Fatalf("TimescaleDB extension required: %v", err)
	}
	schema := pgx.Identifier{fmt.Sprintf("trend_test_%d", time.Now().UnixNano())}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &Postgres{pool: pool}
	t.Cleanup(p.Close)
	return p
}

func TestTrendRebuildAfterLateDelivery(t *testing.T) {
	p := trendTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	now := time.Now().Unix()
	monday := bucketStart(now, week, 4*day) - week
	h := monday + 10*hour
	var host uint64
	if err := p.pool.QueryRow(ctx, "INSERT INTO hosts(name) VALUES('host') RETURNING hostid").Scan(&host); err != nil {
		t.Fatal(err)
	}
	var item uint64
	if err := p.pool.QueryRow(ctx, "INSERT INTO items(hostid,name,key_) VALUES($1,'test','v') RETURNING itemid", host).Scan(&item); err != nil {
		t.Fatal(err)
	}
	add := func(n int, value string, clock int64) {
		t.Helper()
		v := make([]model.HistoryValue, n)
		for i := range v {
			v[i] = model.HistoryValue{ItemID: item, Value: value, Clock: clock, NS: int64(i)}
		}
		if err := p.InsertHistory(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	drain := func() {
		t.Helper()
		for range 100 {
			done, err := p.ProcessTrendJob(ctx, now, true)
			if err != nil {
				t.Fatal(err)
			}
			if !done {
				return
			}
		}
		t.Fatal("trend work did not drain")
	}
	check := func(table string, start int64, n int, lo, avg, hi float64) {
		t.Helper()
		var count int
		var a, b, c float64
		err := p.pool.QueryRow(ctx, "SELECT num,value_min,value_avg,value_max FROM "+table+" WHERE itemid=$1 AND clock=$2", item, start).Scan(&count, &a, &b, &c)
		if err != nil || count != n || a != lo || b != avg || c != hi {
			t.Fatalf("%s got %d %v %v %v: %v", table, count, a, b, c, err)
		}
	}
	add(10, "1", h+3599)
	drain()
	check("trends", h, 10, 1, 1, 1)
	samples := make([]Sample, 5)
	for i := range samples {
		samples[i] = Sample{ID: fmt.Sprint(i), Address: Address{ItemID: item, HostID: host}, Value: model.HistoryValue{ItemID: item, Value: "4", Clock: h, NS: int64(i)}}
	}
	for range 2 {
		out, err := p.CommitSamples(ctx, samples)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out {
			if r.Status != "stored" {
				t.Fatal(r)
			}
		}
	}
	add(1, "18", h+hour)
	drain()
	check("trends", h, 15, 1, 2, 4)
	check("trends_daily", monday, 16, 1, 3, 18)
	check("trends_weekly", monday, 16, 1, 3, 18)

	// Simulate a stopped worker and a lost transaction. A writer cannot commit its
	// dirty-hour update while another connection owns that job.
	add(1, "3", h)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT 1 FROM trend_work WHERE span=3600 AND itemid=$1 AND bucket=$2 FOR UPDATE", item, h); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	err = p.InsertHistory(short, []model.HistoryValue{{ItemID: item, Clock: h, Value: "7"}})
	stop()
	if err == nil {
		t.Fatal("late write bypassed worker lock")
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// A canceled pgx connection may still hold this row on the server while
	// its transaction rolls back. SKIP LOCKED can legitimately return no work.
	if _, err = p.pool.Exec(ctx, "SELECT 1 FROM trend_work WHERE span=3600 AND itemid=$1 AND bucket=$2 FOR UPDATE", item, h); err != nil {
		t.Fatal(err)
	}
	drain()
	check("trends", h, 16, 1, 33.0/16, 4)

	// Hold the job through a real recomputation. A concurrent worker skips
	// the locked job, while the late writer must recreate it after commit.
	add(1, "3", h)
	locked, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback(ctx)
	if _, err = locked.Exec(ctx, "SELECT 1 FROM trend_work WHERE span=3600 AND itemid=$1 AND bucket=$2 FOR UPDATE", item, h); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.ProcessTrendJob(ctx, now, false); err != nil || ok {
		t.Fatal("worker did not skip locked job", ok, err)
	}
	job := trendJob{span: hour, typ: 0, item: int64(item), start: h}
	if ok, err := job.rebuild(ctx, locked, now); err != nil || !ok {
		t.Fatal(ok, err)
	}
	writer := make(chan error, 1)
	go func() { writer <- p.InsertHistory(ctx, []model.HistoryValue{{ItemID: item, Clock: h, Value: "18"}}) }()
	if _, err = locked.Exec(ctx, "DELETE FROM trend_work WHERE span=3600 AND itemid=$1 AND bucket=$2", item, h); err != nil {
		t.Fatal(err)
	}
	if err = locked.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-writer; err != nil {
		t.Fatal(err)
	}
	drain()
	check("trends", h, 18, 1, 3, 18)
	// Rebuild a closed interval whose raw data has been partially removed.
	if _, err = p.pool.Exec(ctx, "DELETE FROM history WHERE itemid=$1 AND clock=$2 AND ns=0", item, h+3599); err != nil {
		t.Fatal(err)
	}
	add(1, "7", h)
	drain()
	check("trends", h, 18, 1, 3, 18)
	var incomplete bool
	if err = p.pool.QueryRow(ctx, "SELECT incomplete FROM trend_work WHERE span=3600 AND itemid=$1 AND bucket=$2", item, h).Scan(&incomplete); err != nil || !incomplete {
		t.Fatal(incomplete, err)
	}

	// Rounded hourly uint means (1 and 0) would give the wrong daily mean.
	uintItem := item + 1
	for i, v := range []string{"0", "1", "0"} {
		clock := h
		if i == 2 {
			clock += hour
		}
		if err := p.InsertHistory(ctx, []model.HistoryValue{{ItemID: uintItem, ValueType: model.ValueTypeUint, Clock: clock, Value: v}}); err != nil {
			t.Fatal(err)
		}
	}
	drain()
	for _, table := range []string{"trends_daily_uint", "trends_weekly_uint"} {
		var avg, sum, n int64
		if err := p.pool.QueryRow(ctx, "SELECT value_avg,value_sum,num FROM "+table+" WHERE itemid=$1 AND clock=$2", uintItem, monday).Scan(&avg, &sum, &n); err != nil || avg != 0 || sum != 1 || n != 3 {
			t.Fatal(table, avg, sum, n, err)
		}
	}
	// The persisted cursor catches up after two missed hours, with two planners.
	if _, err = p.pool.Exec(ctx, "UPDATE trend_cursor SET next_hour=$1", h); err != nil {
		t.Fatal(err)
	}
	errors := make(chan error, 2)
	for range 2 {
		go func() { errors <- p.PlanTrendHours(ctx, h+2*hour, true) }()
	}
	for range 2 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	var cursor int64
	if err = p.pool.QueryRow(ctx, "SELECT next_hour FROM trend_cursor").Scan(&cursor); err != nil || cursor != h+2*hour {
		t.Fatal(cursor, err)
	}
}

func TestImportRollsBackWhenTrendJobFails(t *testing.T) {
	p := trendTestStore(t)
	ctx := t.Context()
	if _, err := p.pool.Exec(ctx, "ALTER TABLE trend_work ADD CONSTRAINT fail_test_item CHECK (itemid <> 42)"); err != nil {
		t.Fatal(err)
	}
	err := p.InsertHistory(ctx, []model.HistoryValue{{ItemID: 42, Clock: time.Now().Unix(), Value: "4"}})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "fail_test_item" {
		t.Fatalf("expected failure inserting trend job, got %v", err)
	}
	for _, table := range []string{"history", "trend_hour_counts", "trend_work"} {
		var count int
		if err := p.pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE itemid=42").Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s after rollback: count=%d err=%v", table, count, err)
		}
	}
}
