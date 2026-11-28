package history_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	pb "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/store"
)

// Проверка сохранения выданного назначения между подключениями к TimescaleDB.
func TestPersistedProxyAssignment(t *testing.T) {
	dsn := os.Getenv("OMNY_INGEST_TEST_DSN")
	if dsn == "" {
		t.Skip("requires test TimescaleDB")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	pg, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	id := uint64(time.Now().UnixNano())
	var host int64
	if err := db.QueryRow(ctx, "INSERT INTO hosts(name) VALUES($1) RETURNING hostid", fmt.Sprintf("snapshot-%d", id)).Scan(&host); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "INSERT INTO interface(hostid,type,main,useip,dns,port) VALUES($1,1,1,0,'agent.remote','10059')", host); err != nil {
		t.Fatal(err)
	}
	endpoints, err := pg.AgentEndpoints(ctx, []int64{host})
	if err != nil || endpoints[uint64(host)] != "agent.remote:10059" {
		t.Fatal(endpoints, err)
	}
	cfg := &pb.ProxyConfig{ConfigId: "archived", SupportsSampleResults: true, Hosts: []*pb.ProxyHost{{Hostid: uint64(host), Name: "before"}}}
	for range 2 {
		if err := pg.SaveProxySnapshot(ctx, id, cfg); err != nil {
			t.Fatal(err)
		}
	}
	other, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	got, err := other.ProxySnapshot(ctx, id, cfg.ConfigId)
	if err != nil || !proto.Equal(got, cfg) {
		t.Fatal(got, err)
	}
	if _, err = other.ProxySnapshot(ctx, id+1, cfg.ConfigId); err == nil {
		t.Fatal("wrong owner")
	}
	cfg.Hosts = nil
	if err = other.SaveProxySnapshot(ctx, id, cfg); err == nil {
		t.Fatal("snapshot overwritten")
	}
}
