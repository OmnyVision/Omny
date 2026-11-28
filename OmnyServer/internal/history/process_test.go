package history_test

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	pb "omny.dev/proto/proxy/v1"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/grpcapi"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/store"
)

// Дочерний процесс с рабочим обработчиком SendData и собственной сессией PostgreSQL.
func TestReceiverProcess(t *testing.T) {
	ready := os.Getenv("OMNY_TEST_RECEIVER_READY")
	if ready == "" {
		t.Skip("started by crash test")
	}
	ctx := t.Context()
	db, err := store.NewPostgres(ctx, os.Getenv("OMNY_INGEST_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := cache.New()
	if err := c.Reload(ctx, db); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	pb.RegisterProxyServiceServer(g, grpcapi.NewProxyServer(c, history.NewWriter(db, zerolog.Nop())))
	if err := os.WriteFile(ready+".tmp", []byte(ln.Addr().String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ready+".tmp", ready); err != nil {
		t.Fatal(err)
	}
	if err := g.Serve(ln); err != nil {
		t.Fatal(err)
	}
}

func startReceiver(t *testing.T, ctx context.Context, dsn string) (pb.ProxyServiceClient, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ready")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestReceiverProcess$")
	cmd.Env = append(os.Environ(), "OMNY_TEST_RECEIVER_READY="+path, "OMNY_INGEST_TEST_DSN="+dsn)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cmd.Process.Kill()
			cmd.Wait()
		}
	}
	t.Cleanup(stop)
	for ctx.Err() == nil {
		address, err := os.ReadFile(path)
		if err == nil {
			conn, err := grpc.NewClient(string(address), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { conn.Close() })
			return pb.NewProxyServiceClient(conn), stop
		}
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(ctx.Err())
	return nil, nil
}

// Остановка процесса внутри flush и повтор обоих ID после запуска чистого приёмника.
func TestProcessCrashDuringSendData(t *testing.T) {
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
	pg.Close()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	name := fmt.Sprintf("srv01-crash-%d", time.Now().UnixNano())
	var host, item uint64
	if err := db.QueryRow(ctx, "INSERT INTO hosts(name) VALUES($1) RETURNING hostid", name).Scan(&host); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "INSERT INTO items(hostid,name,key_) VALUES($1,'test','cpu') RETURNING itemid", host).Scan(&item); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("application_name", name)
	u.RawQuery = q.Encode()
	client, kill := startReceiver(t, ctx, u.String())
	send := func(c pb.ProxyServiceClient, id string) (*pb.SendDataResponse, error) {
		stream, err := c.SendData(ctx)
		if err != nil {
			return nil, err
		}
		if err := stream.Send(&pb.ProxyData{BatchId: id, Hostid: host, Values: []*pb.ProxyValue{{Itemid: item, SampleId: id, Value: "12", Clock: 100}}}); err != nil {
			return nil, err
		}
		return stream.CloseAndRecv()
	}
	first, second := name+"-1", name+"-2"
	if ack, err := send(client, first); err != nil || ack.GetProcessed() != 1 {
		t.Fatalf("initial commit: %v %v", ack, err)
	}
	lock, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(context.Background())
	if _, err := lock.Exec(ctx, "LOCK TABLE ingest_jobs IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	lost := make(chan error, 1)
	go func() { _, err := send(client, second); lost <- err }()
	for {
		var waiting bool
		if err := lock.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks l JOIN pg_stat_activity a ON a.pid=l.pid
   WHERE l.relation='ingest_jobs'::regclass AND NOT l.granted AND a.application_name=$1)`, name).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-lost:
			t.Fatalf("flush completed before lock: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	kill()
	if err := <-lost; err == nil {
		t.Fatal("received ACK for interrupted flush")
	}
	if err := lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(id string, want int) {
		var h, r, j int
		if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM history WHERE sample_id=$1),
   (SELECT count(*) FROM ingest_receipts WHERE sample_id=$1),(SELECT count(*) FROM ingest_jobs WHERE sample_id=$1)`, id).Scan(&h, &r, &j); err != nil {
			t.Fatal(err)
		}
		if h != want || r != want || j != want {
			t.Fatalf("%s: history=%d receipts=%d jobs=%d", id, h, r, j)
		}
	}
	check(first, 1)
	check(second, 0)
	client, _ = startReceiver(t, ctx, u.String())
	for _, id := range []string{first, second} {
		ack, err := send(client, id)
		if err != nil || ack.GetProcessed() != 1 {
			t.Fatalf("replay: %v %v", ack, err)
		}
		check(id, 1)
	}
}
