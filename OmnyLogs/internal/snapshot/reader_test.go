package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"omny.dev/logs/internal/store"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

const originX = "11111111-1111-4111-8111-111111111111"
const originY = "22222222-2222-4222-8222-222222222222"

func image(t *testing.T, gen, epoch int64, fp string, now time.Time) []*pb.AccessFrame {
	return fixtureImage(t, gen, epoch, 77, originX, fp, now, nil)
}

func fixtureImage(t *testing.T, gen, epoch, owner int64, origin, fp string, now time.Time, challenge []byte) []*pb.AccessFrame {
	t.Helper()
	var b access.Builder
	for _, row := range []*pb.AccessRow{{Hostid: 1, Name: "vm", Revision: 1, ProxyId: owner}, {Kind: pb.AccessRow_AGENT, Name: "vm", Fingerprint: fp}} {
		if err := b.Add(row); err != nil {
			t.Fatal(err)
		}
	}
	frames, err := b.Build(gen, &pb.AccessHeader{Schema: 1, Installation: origin, Challenge: challenge, Epoch: epoch, Revision: 1, RestrictAgent: true,
		PolicyHash: bytes.Repeat([]byte(fp), 32), IssuedMs: now.UnixMilli(), ExpiresMs: now.Add(access.TTL).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	return frames
}

func fixtureReaders(t *testing.T) (*Reader, *Reader, func(string)) {
	t.Helper()
	dsn := os.Getenv("SNAPSHOT_FIXTURE_DSN")
	if dsn == "" {
		t.Skip("verify-logs-snapshot")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := fmt.Sprintf("fixture_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	pool := func() *pgxpool.Pool {
		cfg, e := pgxpool.ParseConfig(dsn)
		if e != nil {
			t.Fatal(e)
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
		db, e := pgxpool.NewWithConfig(ctx, cfg)
		if e != nil {
			t.Fatal(e)
		}
		return db
	}
	a, b := New(pool()), New(pool())
	t.Cleanup(a.db.Close)
	t.Cleanup(b.db.Close)
	if err = store.Migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, e := a.db.Exec(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	return a, b, exec
}

func TestAccessSnapshotPublishRaceAndRestore(t *testing.T) {
	a, b, exec := fixtureReaders(t)
	ctx := t.Context()
	var err error
	start := time.Now()
	until := time.UnixMilli(start.Add(access.TTL).UnixMilli())
	one, renew, two := image(t, 1, 1, "A", start), image(t, 2, 1, "A", start), image(t, 3, 2, "B", start)
	observe := func(r *Reader, f []*pb.AccessFrame) {
		t.Helper()
		if e := r.observe(ctx, f[0], until, 0); e != nil {
			t.Fatal(e)
		}
	}
	observe(a, one)
	if err = a.publish(ctx, one, until); err != nil {
		t.Fatal(err)
	}
	decision := func(r *Reader, fp string, want Category) {
		t.Helper()
		d := r.ResolveLocal(ctx, &pb.Source{Name: "vm", Fingerprint: fp}, Identity{fp, start.Add(time.Hour)})
		if d.Category != want {
			t.Fatalf("got %+v want %s", d, want)
		}
	}
	decision(a, "A", Known)
	exec("CREATE TABLE backup AS TABLE logs_access")
	if d := a.ResolveLocal(ctx, &pb.Source{Name: "vm", Fingerprint: "A"}, Identity{"A", start}); d.Reason != "identity_expired" {
		t.Fatal(d)
	}
	observe(a, renew)
	decision(a, "A", Known)
	ready, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		close(ready)
		select {
		case <-resume:
			done <- a.publish(ctx, renew, until)
		case <-ctx.Done():
		}
	}()
	<-ready
	observe(b, two)
	decision(a, "A", Unknown)
	if err = b.publish(ctx, two, until); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err = <-done; !errors.Is(err, errFence) {
		t.Fatal(err)
	}
	decision(b, "A", Denied)
	decision(b, "B", Known)
	decision(New(a.db), "B", Unknown)
	for _, f := range [][]*pb.AccessFrame{one, two, image(t, 3, 2, "A", start), image(t, 4, 1, "A", start), image(t, 4, 2, "A", start)} {
		if err = a.observe(ctx, f[0], until, 0); !errors.Is(err, errFence) {
			t.Fatal("replay", err)
		}
	}
	foreign := image(t, 5, 3, "C", start)
	foreign[0].Header.Installation = "other"
	if err = a.observe(ctx, foreign[0], until, 0); !errors.Is(err, errFence) {
		t.Fatal(err)
	}
	data, _ := access.Encode(two)
	var ok bool
	if err = b.db.QueryRow(ctx, `SELECT generation=3 AND revision=1 AND expires_ms=$1 AND image=$2 AND digest=$3 AND issued_ms=$4 FROM logs_access`, until.UnixMilli(), data, two[len(two)-1].Seal.Digest, start.UnixMilli()).Scan(&ok); err != nil || !ok {
		t.Fatal("durable generation", err)
	}
	b.now = func() time.Time { return start.Add(-3 * time.Second) }
	if d := b.LookupLocal(ctx, 1); d.Reason != "clock" {
		t.Fatal(d)
	}
	b.now = time.Now
	decision(b, "B", Unknown)
	fresh := image(t, 6, 2, "B", start)
	observe(b, fresh)
	if err = b.publish(ctx, fresh, until); err != nil {
		t.Fatal(err)
	}
	// Simulate restoring only Logs. A live process has a higher witness.
	exec("DELETE FROM logs_access; INSERT INTO logs_access TABLE backup")
	if d := b.LookupLocal(ctx, 1); d.Reason != "superseded" {
		t.Fatal(d)
	}
	// Both databases back at G1: a new process has no witness.
	restarted := New(b.db)
	if d := restarted.LookupLocal(ctx, 1); d.Reason != "unconfirmed" {
		t.Fatal(d)
	}
	if err = restarted.observe(ctx, one[0], until, 0); !errors.Is(err, errFence) {
		t.Fatal(err)
	}
	restored := image(t, 7, 3, "B", start)
	observe(b, restored)
	if err = b.publish(ctx, restored, until); err != nil {
		t.Fatal(err)
	}
	decision(b, "B", Known)
	exec("INSERT INTO log_hosts VALUES(1,true,2)")
	decision(b, "B", Unknown)
}

type blockedClient struct{ started chan struct{} }

func (c blockedClient) Fetch(ctx context.Context, _ *pb.AccessRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.AccessFrame], error) {
	close(c.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestAccessSnapshotWorkerCancel(t *testing.T) {
	for range 5 {
		ctx, cancel := context.WithCancel(t.Context())
		c := blockedClient{make(chan struct{})}
		done := make(chan struct{})
		go func() { defer close(done); New(nil).Run(ctx, c) }()
		<-c.started
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("worker leaked")
		}
	}
}

func TestAccessSnapshotTransferWaitsForWriter(t *testing.T) {
	dsn := os.Getenv("SNAPSHOT_FIXTURE_DSN")
	if dsn == "" {
		t.Skip("verify-logs-snapshot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	writer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if _, err = writer.Exec(ctx, "SET LOCAL ROLE logs_writer; UPDATE logs_access SET high=high"); err != nil {
		t.Fatal(err)
	}
	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback(ctx)
	pid := int64(gate.Conn().PgConn().PID())
	done := make(chan error, 1)
	go func() { _, e := gate.Exec(ctx, "UPDATE logs_transfer_gate SET paused=true"); done <- e }()
	var waiting bool
	for !waiting {
		if err = pool.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1))>0", pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-done:
			t.Fatalf("did not wait: %v", e)
		default:
		}
	}
	if err = writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

type fullHistory struct{ pb.AccessSnapshotsClient }

func (fullHistory) Fetch(context.Context, *pb.AccessRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[pb.AccessFrame], error) {
	return nil, status.Error(codes.ResourceExhausted, "snapshot capacity exceeded")
}

func TestCapacityFailureDoesNotRenewLease(t *testing.T) {
	r, _, _ := fixtureReaders(t)
	ctx := t.Context()
	start := time.Now().Truncate(time.Millisecond)
	until := start.Add(access.TTL)
	frames := image(t, 1, 1, "A", start)
	if err := r.observe(ctx, frames[0], until, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.publish(ctx, frames, until); err != nil {
		t.Fatal(err)
	}
	before := r.active.Load()
	if err := r.Refresh(ctx, fullHistory{}); reason(err) != "capacity" {
		t.Fatal(err)
	}
	if r.active.Load() != before || r.LookupLocal(ctx, 1).Category != Known {
		t.Fatal("changed published generation")
	}
	r.now = func() time.Time { return until }
	if d := r.LookupLocal(ctx, 1); d.Category != Unknown {
		t.Fatal("expired generation served", d)
	}
}
