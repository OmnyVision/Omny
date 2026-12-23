package history

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Проверка отказа и восстановления на одноразовом сервисном контейнере CI.
func TestIngestRecovery(t *testing.T) {
	container := os.Getenv("OMNY_INGEST_TEST_CONTAINER")
	if container == "" {
		t.Skip("requires disposable CI TimescaleDB container")
	}
	dsn := os.Getenv("OMNY_INGEST_TEST_DSN")
	if dsn == "" {
		t.Fatal("missing test DSN")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	boot := func() (*store.Postgres, *Writer) {
		pg, err := store.NewPostgres(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		return pg, NewWriter(pg, zerolog.Nop())
	}
	command := func(args ...string) error {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %w", out, err)
		}
		return nil
	}
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("recovery-%d-", time.Now().UnixNano())
	var host, item uint64
	if err := db.QueryRow(ctx, "INSERT INTO hosts(name) VALUES($1) RETURNING hostid", prefix).Scan(&host); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "INSERT INTO items(hostid,name,key_) VALUES($1,'test','cpu') RETURNING itemid", host).Scan(&item); err != nil {
		t.Fatal(err)
	}
	alerts, verifyAlerts := prepareAlertRestart(t, ctx, db, dsn)
	db.Close(ctx)
	pg, w := boot()
	const n = 48
	values := make([]store.Sample, n)
	for i := range values {
		v := model.HistoryValue{ItemID: item, Clock: time.Now().Unix(), NS: int64(i), Value: fmt.Sprint(i)}
		values[i] = LocalSample("poll", fmt.Sprintf("%s%d", prefix, i), v)
	}
	committed := map[string]bool{}
	r, err := w.Write(ctx, "before", values[:n/2])
	if err != nil || r.Processed != n/2 {
		t.Fatalf("before outage: %v %v", r, err)
	}
	for _, result := range r.Results {
		committed[result.SampleID] = true
	}
	if err := command("stop", "--time", "3", container); err != nil {
		t.Fatal(err)
	}
	stopped := true
	defer func() {
		if stopped {
			if err := command("start", container); err != nil {
				t.Error(err)
			}
		}
	}()
	if _, err := alerts.ClaimAlertJob(ctx); err == nil || errors.Is(err, store.ErrNotFound) || ctx.Err() != nil {
		t.Fatal("expected database outage during alert claim", err)
	}
	var wg sync.WaitGroup
	for _, s := range values[n/2:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !w.Acquire() {
				return
			}
			defer w.Release()
			r, err := w.Write(ctx, s.ID, []store.Sample{s})
			if err != nil || r.Processed != 0 || len(r.Results) != 1 || r.Results[0].Status != "retry" {
				t.Errorf("outage: %v %v", r, err)
			}
		}()
	}
	wg.Wait()
	w.Shutdown(ctx)
	pg.Close()
	if err := command("start", container); err != nil {
		t.Fatal(err)
	}
	stopped = false
	for {
		db, err = pgx.Connect(ctx, dsn)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(err)
		case <-time.After(250 * time.Millisecond):
		}
	}
	defer db.Close(ctx)
	verifyAlerts()
	pg, w = boot()
	defer pg.Close()
	for _, s := range values {
		r, err := w.Write(ctx, s.ID, []store.Sample{s})
		if err != nil || r.Processed != 1 {
			t.Fatalf("replay %s: %v %v", s.ID, r, err)
		}
		committed[s.ID] = true
	}
	rows, err := db.Query(ctx, `SELECT g.n, (SELECT count(*) FROM ingest_receipts WHERE sample_id=$2 || g.n::text),
   (SELECT count(*) FROM history WHERE itemid=$1 AND ns=g.n AND value=g.n AND sample_id=$2 || g.n::text)
   FROM generate_series(0,$3::integer-1) g(n)`, item, prefix, n)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var i, receipts, points int
		if err := rows.Scan(&i, &receipts, &points); err != nil {
			t.Fatal(err)
		}
		id := values[i].ID
		if !committed[id] || receipts != 1 || points != 1 {
			t.Fatalf("sample %s: receipts=%d points=%d", id, receipts, points)
		}
		delete(committed, id)
	}
	if rows.Err() != nil || len(committed) != 0 {
		t.Fatalf("unverified IDs %v: %v", committed, rows.Err())
	}
}
