package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/store"
)

func newHistoryAPI(t *testing.T) (*Server, *store.Postgres, *pgx.Conn) {
	dsn := os.Getenv("OMNY_TREND_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable TimescaleDB")
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(context.Background()) })
	schema := fmt.Sprintf("import_%d", time.Now().UnixNano())
	if _, err = db.Exec(ctx, "create schema "+schema+";set search_path="+schema+",public"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), "drop schema "+schema+" cascade"); err != nil {
			t.Error(err)
		}
	})
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	pg, err := store.NewPostgres(ctx, dsn+sep+"search_path="+schema+",public")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	if _, err = db.Exec(ctx, `insert into hosts(name) values('h');insert into items(hostid,name,key_,type,master_itemid) values(1,'a','a',2,null),(1,'b','b',18,1)`); err != nil {
		t.Fatal(err)
	}
	c := cache.New()
	if err = c.Reload(ctx, pg); err != nil {
		t.Fatal(err)
	}
	s := New(pg, c, zerolog.Nop())
	s.SetWriter(history.NewWriter(pg, zerolog.Nop()))
	return s, pg, db
}

func TestDependentImport(t *testing.T) {
	s, pg, db := newHistoryAPI(t)
	ctx := t.Context()
	for _, body := range []string{`{"values":[{"itemid":1,"clock":100,"value":"21"}]}`, `{"batch_id":"batch","values":[{"itemid":1,"clock":100,"value":"21","sample_id":"one"},{"itemid":1,"clock":100,"value":"bad","sample_id":"two"}]}`} {
		for range 2 {
			w := httptest.NewRecorder()
			s.importHistory(w, httptest.NewRequest("POST", "/api/v1/history/import", strings.NewReader(body)))
			var reply struct {
				Result struct {
					Imported int
					Results  []protocol.SampleResult
				}
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Result.Imported != 1 {
				t.Fatal(w.Body.String())
			}
			if strings.Contains(body, "batch_id") && (len(reply.Result.Results) != 2 || reply.Result.Results[0].Status != "stored" || reply.Result.Results[1].Status != "rejected") {
				t.Fatal(reply)
			}
		}
	}
	for i := range 4 {
		ok, err := pg.ProcessDependent(ctx)
		if err != nil || ok != (i < 3) {
			t.Fatal(ok, err)
		}
	}
	var valid bool
	err := db.QueryRow(ctx, `select count(*)=6 and count(*) filter(where itemid=2)=3 and
 (select sum(samples)=6 from trend_hour_counts) and (select count(*)=4 from ingest_jobs)
 and (select count(*)=3 from dependent_inputs) from history`).Scan(&valid)
	if err != nil || !valid {
		t.Fatal(valid, err)
	}
}
