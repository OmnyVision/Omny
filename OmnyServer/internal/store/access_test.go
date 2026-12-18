package store

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
	proxy "omny.dev/proto/proxy/v1"
)

func TestAccessSnapshotProjection(t *testing.T) {
	c := &proxy.ProxyConfig{ConfigId: "C", LogsAddress: "redacted-address", Hosts: []*proxy.ProxyHost{{Hostid: 1, Name: "vm", AcceptsLogs: true}, {Hostid: 2, Name: "redacted-host"}}}
	raw, err := proto.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var b access.Builder
	if new(grantHistory).add(&b, 77, "C", raw) != nil || new(grantHistory).add(&b, 77, "other", raw) == nil || new(grantHistory).add(&b, 77, "C", []byte{255}) == nil {
		t.Fatal("history")
	}
	frames, err := b.Build(1, &pb.AccessHeader{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := access.Encode(frames)
	if err != nil || bytes.Contains(data, []byte("redacted")) || len(frames[1].Rows) != 2 {
		t.Fatal("projection")
	}
	c.Hosts = append(c.Hosts, c.Hosts[0])
	raw, _ = proto.Marshal(c)
	if new(grantHistory).add(&b, 77, "C", raw) == nil {
		t.Fatal("duplicate id")
	}
}

func TestAccessSnapshotConsistentCut(t *testing.T) {
	db := trendTestStore(t)
	ctx := t.Context()
	exec := func(sql string) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO hosts(name,proxyid) SELECT 'vm-'||n,77 FROM generate_series(1,600)n")
	first, err := db.LogChanges(ctx, 0)
	if err != nil || len(first.Events) != 256 || first.HighWater != 600 {
		t.Fatal(err)
	}
	rest, err := db.LogChanges(ctx, 512)
	if err != nil || len(rest.Events) != 88 {
		t.Fatal(err)
	}
	_, err = db.pool.CopyFrom(ctx, pgx.Identifier{"proxy_snapshots"}, []string{"proxy_id", "config_id", "body"}, pgx.CopyFromSlice(2000, func(i int) ([]any, error) {
		key := strconv.Itoa(i)
		raw, e := proto.Marshal(&proxy.ProxyConfig{ConfigId: key, Hosts: []*proxy.ProxyHost{{Hostid: 1, Name: "vm-1", AcceptsLogs: true}}})
		return []any{int64(77), key, raw}, e
	}))
	if err != nil {
		t.Fatal(err)
	}
	cut := func(epoch int64) []*pb.AccessFrame {
		t.Helper()
		started := time.Now()
		h := &pb.AccessHeader{Schema: 1, PolicyHash: bytes.Repeat([]byte{byte(epoch)}, 32), Epoch: epoch, Challenge: make([]byte, 32)}
		var builder access.Builder
		g, e := db.AccessCut(ctx, h, &builder, started.Add(time.Hour))
		if e != nil {
			t.Fatal(e)
		}
		f, e := builder.Build(g, h)
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("generation %d, %d pages, %s", g, len(f)-2, time.Since(started))
		return f
	}
	f := cut(1)
	exec("UPDATE hosts SET proxyid=88 WHERE hostid=1")
	g := cut(1)
	if f[0].Header.Revision != g[0].Header.Revision || bytes.Equal(f[0].Header.ContentHash, g[0].Header.ContentHash) {
		t.Fatal("proxy-only change")
	}
	i := 0
	_, err = access.Receive(func() (*pb.AccessFrame, error) {
		if i == 2 {
			exec("DELETE FROM hosts WHERE hostid=1; INSERT INTO hosts(name) VALUES('vm-1')")
			next := cut(2)
			if db.AccessCurrent(ctx, g[0].Header) || !db.AccessCurrent(ctx, next[0].Header) {
				t.Fatal("policy fence")
			}
			if !next[1].Rows[0].Deleted || !next[3].Rows[88].Reused {
				t.Fatal("incarnation")
			}
			online, e := db.LogHost(ctx, 0, "vm-1")
			if e != nil || online.Hostid != 601 {
				t.Fatal(online, e)
			}
		}
		if i == len(g) {
			return nil, io.EOF
		}
		frame := g[i]
		i++
		return frame, nil
	}, g[0].Header.Challenge, func(*pb.AccessFrame) error { return nil })
	if err != nil || g[1].Rows[0].Deleted || g[1].Rows[0].ProxyId != 88 {
		t.Fatal(err)
	}
	if _, err = db.AccessCut(ctx, f[0].Header, new(access.Builder), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("stale policy")
	}
}

func TestRepeatedGrantCapacity(t *testing.T) {
	var c proxy.ProxyConfig
	for i := 1; i <= 1000; i++ {
		c.Hosts = append(c.Hosts, &proxy.ProxyHost{Hostid: uint64(i), Name: "host-" + strconv.Itoa(i), AcceptsLogs: true})
	}
	var compact, legacy access.Builder
	var old grantHistory
	current := grantHistory{shared: make(map[grantKey]string)}
	for i := range 100 {
		c.ConfigId = strconv.Itoa(i)
		raw, err := proto.Marshal(&c)
		if err != nil {
			t.Fatal(err)
		}
		if err := current.add(&compact, 77, c.ConfigId, raw); err != nil {
			t.Fatal(err)
		}
		err = old.add(&legacy, 77, c.ConfigId, raw)
		if i < 99 && err != nil || i == 99 && !errors.Is(err, access.ErrLimit) {
			t.Fatal(i, err)
		}
	}
	if rows, _ := compact.Usage(); rows != 1100 {
		t.Fatal(rows)
	}
	c.Hosts[0].Name = "changed"
	c.ConfigId = "changed"
	raw, _ := proto.Marshal(&c)
	if err := current.add(&compact, 77, c.ConfigId, raw); err != nil {
		t.Fatal(err)
	}
	if rows, _ := compact.Usage(); rows != 2101 {
		t.Fatal(rows)
	}
	for _, delta := range []int{-1, 0, 1} {
		g := grantHistory{bytes: access.MaxSourceBytes - len(raw) + delta}
		err := g.add(new(access.Builder), 77, c.ConfigId, raw)
		if delta <= 0 && err != nil || delta > 0 && !errors.Is(err, access.ErrLimit) {
			t.Fatal(delta, err)
		}
	}
}

func TestChangingGrantCapacity(t *testing.T) {
	for _, extra := range []int{0, 1} {
		var b access.Builder
		if extra != 0 {
			if err := b.Add(&pb.AccessRow{Hostid: 1, Name: "vm-0", Revision: 1}); err != nil {
				t.Fatal(err)
			}
		}
		h := grantHistory{shared: make(map[grantKey]string)}
		for v := 0; v < 100; v++ {
			c := &proxy.ProxyConfig{ConfigId: strconv.Itoa(v)}
			for i := 0; i < 1000; i++ {
				c.Hosts = append(c.Hosts, &proxy.ProxyHost{
					Hostid: uint64(i + 1), Name: "vm-" + strconv.Itoa(i), AcceptsLogs: i != v,
				})
			}
			raw, err := proto.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			err = h.add(&b, 77, c.ConfigId, raw)
			if v == 99 && extra == 1 {
				if !errors.Is(err, access.ErrLimit) {
					t.Fatalf("expected ErrLimit, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("version %d: %v", v, err)
			}
		}
		rows, size := b.Usage()
		t.Logf("catalogue=%d rows=%d bytes=%d", extra, rows, size)
		if extra == 0 {
			frames, err := b.Build(1, &pb.AccessHeader{Schema: access.CompactSchema})
			if err != nil {
				t.Fatal(err)
			}
			data, err := access.Encode(frames)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("complete encoded_bytes=%d", len(data))
		}
		if rows != access.MaxRows {
			t.Fatalf("unexpected rows %d", rows)
		}
	}
}

func TestGrantBodyLimit(t *testing.T) {
	for _, delta := range []int{-1, 0, 1} {
		c := &proxy.ProxyConfig{ConfigId: "a", LogsAddress: "x"}
		c.LogsAddress = string(bytes.Repeat([]byte{'x'}, access.MaxBytes+delta-proto.Size(c)-2))
		raw, err := proto.Marshal(c)
		if err != nil || len(raw) != access.MaxBytes+delta {
			t.Fatal(err, len(raw))
		}
		err = new(grantHistory).add(new(access.Builder), 77, "a", raw)
		if delta <= 0 && err != nil || delta > 0 && !errors.Is(err, access.ErrLimit) {
			t.Fatal(delta, err)
		}
	}
}
