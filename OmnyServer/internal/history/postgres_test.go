package history

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Проверка фиксации на отдельной тестовой PostgreSQL с расширением TimescaleDB.
func TestPostgresReceipts(t *testing.T) {
	dsn := os.Getenv("OMNY_INGEST_TEST_DSN")
	if dsn == "" {
		t.Skip("set OMNY_INGEST_TEST_DSN to a test TimescaleDB")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	replicas := make([]*Writer, 2)
	var worker *store.Postgres
	for i := range replicas {
		pg, err := store.NewPostgres(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer pg.Close()
		worker = pg
		replicas[i] = NewWriter(pg, zerolog.Nop())
	}
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	prefix := fmt.Sprintf("srv01-%d", time.Now().UnixNano())
	var host, item uint64
	if err := db.QueryRow(ctx, "insert into hosts(name) values($1) returning hostid", prefix).Scan(&host); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "insert into items(hostid,name,key_) values($1,'test','cpu') returning itemid", host).Scan(&item); err != nil {
		t.Fatal(err)
	}
	c := cache.New()
	c.AddHost(model.Host{HostID: host, Name: prefix})
	c.AddItem(model.Item{HostID: host, ItemID: item, Key: "cpu"})
	a := protocol.AgentData{Host: prefix, Key: "cpu", Value: "12", SampleID: prefix + "-a", Clock: 100}
	good := Metric(c, a, 0, 0)
	b := a
	b.SampleID = prefix + "-b"
	b.Value = "broken"
	bad := Metric(c, b, 0, 0)
	missing := good
	missing.ID = prefix + "-rollback"
	constraint := pgx.Identifier{fmt.Sprintf("srv01_fail_%d", item)}.Sanitize()
	if _, err := db.Exec(ctx, fmt.Sprintf("ALTER TABLE ingest_jobs ADD CONSTRAINT %s CHECK (itemid <> %d) NOT VALID", constraint, item)); err != nil {
		t.Fatal(err)
	}
	drop := "ALTER TABLE ingest_jobs DROP CONSTRAINT IF EXISTS " + constraint
	defer db.Exec(context.Background(), drop)
	write := func(w *Writer, samples ...store.Sample) Report {
		r, err := w.Write(ctx, "batch", samples)
		if err != nil {
			t.Error(err)
		}
		return r
	}
	count := func(id string) (history, receipts, jobs int) {
		err := db.QueryRow(ctx, `select (select count(*) from history where itemid=$1),
   (select count(*) from ingest_receipts where sample_id=$2),
   (select count(*) from ingest_jobs where itemid=$1)`, item, id).Scan(&history, &receipts, &jobs)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if r := write(replicas[0], missing); r.Results[0].Status != "retry" {
		t.Fatal(r)
	}
	if h, r, j := count(missing.ID); h+r+j != 0 {
		t.Fatalf("rollback: %d %d %d", h, r, j)
	}
	if _, err := db.Exec(ctx, drop); err != nil {
		t.Fatal(err)
	}
	good.ID = missing.ID
	a.SampleID = missing.ID
	first := write(replicas[0], good, bad)
	if first.Results[0].Status != "stored" || first.Results[1].Reason != "invalid_value_type" {
		t.Fatal(first)
	}
	c.RemoveItem(item)
	repeat := Metric(c, a, host, item)
	var wg sync.WaitGroup
	for _, w := range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := write(w, repeat)
			if r.Processed != 1 {
				t.Error(r)
			}
		}()
	}
	wg.Wait()
	if h, r, j := count(good.ID); h != 1 || r != 1 || j != 1 {
		t.Fatalf("lost ACK replay: %d %d %d", h, r, j)
	}
	repeat.Hash[0]++
	if r := write(replicas[0], repeat); r.Results[0].Reason != "sample_id_conflict" {
		t.Fatal(r)
	}
	good.ID = prefix + "-race"
	for _, w := range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := write(w, good); r.Processed != 1 {
				t.Error(r)
			}
		}()
	}
	wg.Wait()
	if h, r, j := count(good.ID); h != 2 || r != 1 || j != 2 {
		t.Fatalf("concurrent insert: %d %d %d", h, r, j)
	}
	log := VMLog(c, prefix, protocol.LogEntry{SampleID: prefix + "-log", Source: "system", Clock: 110, Message: "hello"})
	for _, w := range replicas {
		if r := write(w, log); r.Processed != 1 {
			t.Fatal(r)
		}
	}
	var logs int
	if err := db.QueryRow(ctx, "select count(*) from vm_logs where hostid=$1", host).Scan(&logs); err != nil || logs != 1 {
		t.Fatalf("logs %d: %v", logs, err)
	}

	if _, err := db.Exec(ctx, "DELETE FROM items WHERE itemid=$1", item); err != nil {
		t.Fatal(err)
	}
	replay := Metric(c, a, host, item)
	if r := write(replicas[1], replay); r.Processed != 1 {
		t.Fatalf("receipt after item deletion: %v", r)
	}
	replay.AllowedHosts = []string{"different-host"}
	if r := write(replicas[1], replay); r.Results[0].Reason != "source_mismatch" {
		t.Fatal(r)
	}
	workerCtx, stop := context.WithCancel(ctx)
	claimed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		worker.RunIngestJobs(workerCtx, func(jobCtx context.Context, id uint64) error {
			if id == item {
				close(claimed)
				<-jobCtx.Done()
				return jobCtx.Err()
			}
			return nil
		}, zerolog.Nop())
	}()
	select {
	case <-claimed:
	case <-ctx.Done():
		stop()
		t.Fatal(ctx.Err())
	}
	stop()
	<-done
	if _, err := db.Exec(ctx, "UPDATE ingest_jobs SET available_at=now() WHERE itemid=$1", item); err != nil {
		t.Fatal(err)
	}
	workerCtx, stop = context.WithCancel(ctx)
	done = make(chan struct{})
	go func() {
		defer close(done)
		worker.RunIngestJobs(workerCtx, func(context.Context, uint64) error { return nil }, zerolog.Nop())
	}()
	defer func() { stop(); <-done }()
	for {
		var jobs int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM ingest_jobs WHERE itemid=$1", item).Scan(&jobs); err != nil {
			t.Fatal(err)
		}
		if jobs == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
