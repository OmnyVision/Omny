package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

func TestRestoreLeaseBounds(t *testing.T) {
	start := time.Now().Truncate(time.Millisecond)
	frames := fixtureImage(t, 1, 1, 77, originX, "a", start, make([]byte, 32))
	data, err := access.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	w := &witness{dir: t.TempDir(), key: []byte("replica")}
	until := start.Add(8 * time.Second)
	if err = w.save(&lease{confirmed: start, until: until}, data); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		l, err := w.load()
		if err != nil || !l.until.Equal(until) {
			t.Fatal(err)
		}
		for _, delta := range []time.Duration{-time.Millisecond, 0, time.Millisecond} {
			if valid(l.head, until.Add(-access.Skew+delta), l.until) != (delta < 0) {
				t.Fatal(delta)
			}
		}
	}
	original, err := os.ReadFile(w.path())
	if err != nil {
		t.Fatal(err)
	}
	other := *w
	other.key = []byte("wrong replica")
	if _, err = other.load(); err == nil {
		t.Fatal("identity")
	}
	for _, data := range [][]byte{nil, original[:16], original[:len(original)-1], append(bytes.Clone(original), 0), bytes.Repeat([]byte{0}, 1024)} {
		if err = os.WriteFile(w.path(), data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = w.load(); err == nil {
			t.Fatal("partial witness")
		}
	}
}

func TestRestoreRejectsPartialState(t *testing.T) {
	a, b, exec := fixtureReaders(t)
	ctx := t.Context()
	start := time.Now().Truncate(time.Millisecond)
	exec("INSERT INTO log_hosts VALUES(1,false,1); UPDATE logs_sync SET revision=1")
	a.disk = &witness{dir: t.TempDir(), permit: originY, key: []byte("a")}
	for i, r := range []*Reader{a, b} {
		frames := fixtureImage(t, int64(i+1), 1, 77, originX, "a", start, make([]byte, 32))
		until := start.Add(time.Duration(30+i) * time.Second)
		if err := r.observe(ctx, frames[0], until, 0); err != nil {
			t.Fatal(err)
		}
		if err := r.publish(ctx, frames, until); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO logs_permit(origin,epoch,transfer_epoch,namespace,policy,activation) SELECT origin,epoch,observed_transfer,gen_random_uuid(),policy,'" + originY + "' FROM logs_access")
	restore := func() error {
		r := New(a.db)
		r.disk = a.disk
		if err := r.Restore(ctx); err != nil {
			return err
		}
		d := r.LookupLocal(ctx, 1)
		if d.Generation != 1 || !d.Until.Equal(start.Add(30*time.Second)) || d.Category != Known {
			t.Fatal(d)
		}
		return nil
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	generation := int64(2)
	stream := &fixtureStream{build: func(challenge []byte) []*pb.AccessFrame {
		generation++
		return fixtureImage(t, generation, 1, 77, originX, "a", time.Now().Truncate(time.Millisecond), challenge)
	}}
	for _, damage := range []string{"DELETE FROM log_hosts", "UPDATE log_hosts SET deleted=true", "UPDATE log_hosts SET revision=0"} {
		exec(damage)
		r := New(a.db)
		r.disk = a.disk
		if r.Restore(ctx) == nil {
			t.Fatal("restored", damage)
		}
		if r.Refresh(ctx, stream) == nil || r.LookupLocal(ctx, 1).Category != Unknown {
			t.Fatal("renewal opened partial catalogue", damage)
		}
		exec("INSERT INTO log_hosts VALUES(1,false,1) ON CONFLICT(hostid) DO UPDATE SET deleted=false,revision=1")
		if err := r.Refresh(ctx, stream); err != nil || r.LookupLocal(ctx, 1).Category != Known {
			t.Fatal("repair", damage, err)
		}
	}
	exec("UPDATE logs_access SET digest=decode('00','hex')")
	if err := restore(); err == nil {
		t.Fatal("corrupt shared image")
	}
}

func TestMetricsFirstAfterExpiry(t *testing.T) {
	r, _, exec := fixtureReaders(t)
	ctx := t.Context()
	exec("INSERT INTO log_hosts VALUES(1,false,1); UPDATE logs_sync SET revision=1")
	r.disk = &witness{dir: t.TempDir(), permit: originY, key: []byte("a")}
	start := time.Now().Truncate(time.Millisecond)
	frames := fixtureImage(t, 1, 1, 77, originX, "a", start, make([]byte, 32))
	until := start.Add(30 * time.Second)
	if err := r.observe(ctx, frames[0], until, 0); err != nil {
		t.Fatal(err)
	}
	if err := r.publish(ctx, frames, until); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO logs_permit(origin,epoch,transfer_epoch,namespace,policy,activation) SELECT origin,epoch,observed_transfer,gen_random_uuid(),policy,'" + originY + "' FROM logs_access")
	if r.LookupLocal(ctx, 1).Category != Known {
		t.Fatal("untrusted fixture")
	}
	r.now = func() time.Time { return until }
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	stats.Delete("lease")
	stats.Delete("expired_or_clock")
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		r.Run(worker, fullHistory{})
	}()
	done := make(chan string, 1)
	go func() {
		for stats.Get("lease") == nil && worker.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		done <- stats.String()
	}()
	select {
	case body := <-done:
		cancel()
		<-stopped
		var result struct{ Lease struct{ Trusted *bool } }
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		if result.Lease.Trusted == nil || *result.Lease.Trusted || r.active.Load() != nil || stats.Get("expired_or_clock").String() != "1" {
			t.Fatalf("expiry not reported: %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("metrics blocked on first expired lease")
	}
}

func TestSnapshotRequestsMissingCatalogueRevision(t *testing.T) {
	r, _, exec := fixtureReaders(t)
	r.disk = &witness{dir: t.TempDir(), permit: originY, key: []byte("a")}
	var generation int64
	stream := &fixtureStream{build: func(challenge []byte) []*pb.AccessFrame {
		generation++
		return fixtureImage(t, generation, 1, 77, originX, "a", time.Now().Truncate(time.Millisecond), challenge)
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		if err := r.Refresh(ctx, stream); !errors.Is(err, errFence) || r.CatalogueVerified() {
			t.Fatalf("published before sync: %v", err)
		}
	}
	select {
	case rev := <-r.SyncNeeded():
		if rev != 1 {
			t.Fatal(rev)
		}
	default:
		t.Fatal("no catalogue wakeup")
	}
	exec("UPDATE logs_sync SET revision=1")
	if err := r.Refresh(ctx, stream); !errors.Is(err, errFence) || r.CatalogueVerified() {
		t.Fatal("missing host accepted", err)
	}
	select {
	case <-r.SyncNeeded():
		t.Fatal("unexpected wakeup for matching cursor")
	default:
	}
	exec("INSERT INTO log_hosts VALUES(1,false,1)")
	if err := r.Refresh(ctx, stream); err != nil || !r.CatalogueVerified() {
		t.Fatal("failed after catalogue repair", err)
	}
}
