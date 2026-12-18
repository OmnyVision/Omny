package snapshot

import (
	"testing"
	"time"

	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

func TestResolveLocalParity(t *testing.T) {
	for _, ingest := range []int{0, 1, 2} {
		for _, agent := range []int{0, 1, 2} {
			h := &pb.AccessHeader{RestrictIngest: ingest != 0, RestrictAgent: agent != 0, Revision: 1}
			rows := []*pb.AccessRow{{Hostid: 1, Name: "vm", Revision: 1}}
			if ingest == 2 {
				rows = append(rows, &pb.AccessRow{Kind: pb.AccessRow_INGEST, Fingerprint: "A", Name: "vm"})
			}
			if agent == 2 {
				rows = append(rows, &pb.AccessRow{Kind: pb.AccessRow_AGENT, Fingerprint: "A", Name: "vm"})
			}
			x, err := makeIndex([]*pb.AccessFrame{{Header: h, Rows: rows}})
			if err != nil {
				t.Fatal(err)
			}
			for i, s := range []*pb.Source{{Fingerprint: "A", Name: "vm"}, {Fingerprint: "B", Name: "vm"}, {Fingerprint: "A", Name: "VM"}, {Fingerprint: "A", Name: "vm", Hostid: 1}, {Fingerprint: "A", Name: "vm", ConfigId: "C"}, {Name: "vm"}} {
				d := x.resolve(Decision{}, s)
				want := Denied
				if i == 0 && ingest != 1 && agent != 1 || i == 5 && ingest == 0 || (i == 1 || i == 2) && ingest == 0 && agent == 0 {
					want = Known
				}
				if i == 2 && want == Known {
					want = Unknown
				}
				if d.Category != want || want == Known && (d.Deleted != (i == 2) || !d.Deleted && d.HostID != 1) {
					t.Fatalf("maps %d %d case %d: %+v", ingest, agent, i, d)
				}
			}
		}
	}
	if New(nil).ResolveLocal(t.Context(), &pb.Source{Name: "vm"}, Identity{}).Reason != "identity_unverified" {
		t.Fatal("unverified delegation")
	}
}

func TestHistoricalProxyAssignmentAndHostLifecycle(t *testing.T) {
	rows := []*pb.AccessRow{
		{Hostid: 1, Name: "renamed", Revision: 2, ProxyId: 88},
		{Kind: pb.AccessRow_BINDING, ProxyId: 77, Fingerprint: "P"},
		{Kind: pb.AccessRow_BINDING, ProxyId: 77, Fingerprint: "P2"},
		{Kind: pb.AccessRow_BINDING, ProxyId: 88, Fingerprint: "Q"},
		{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: 77, ConfigId: "C1"},
		{Kind: pb.AccessRow_GRANT, ProxyId: 77, ConfigId: "C1", Hostid: 1, Name: "vm"},
		{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: 77, ConfigId: "C2"},
		{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: 88, ConfigId: "C1"},
	}
	x, err := makeIndex([]*pb.AccessFrame{{Header: &pb.AccessHeader{Revision: 2}, Rows: rows}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fp, key string
		id      int64
		want    Category
	}{
		{"P", "C1", 1, Known}, {"P2", "C1", 1, Known}, {"Q", "C1", 1, Denied}, {"P", "C2", 1, Denied}, {"P", "C3", 1, Unknown}, {"P", "C1", 2, Denied}, {"P", "", 1, Denied}, {"P", "C1", 0, Denied}, {"agent", "C1", 1, Denied},
	} {
		d := x.resolve(Decision{}, &pb.Source{Proxied: true, Fingerprint: tc.fp, ConfigId: tc.key, Name: "vm", Hostid: tc.id})
		if d.Category != tc.want || d.Deleted {
			t.Fatal(tc, d)
		}
	}
	old := &pb.Source{Proxied: true, Fingerprint: "P", Name: "vm", ConfigId: "C1", Hostid: 1}
	rows[0] = &pb.AccessRow{Hostid: 1, Name: "renamed", Revision: 3, Deleted: true}
	rows = append(rows, &pb.AccessRow{Hostid: 2, Name: "vm", Revision: 4, Reused: true})
	x, err = makeIndex([]*pb.AccessFrame{{Header: &pb.AccessHeader{Revision: 4}, Rows: rows}})
	if err != nil {
		t.Fatal(err)
	}
	if d := x.resolve(Decision{}, old); !d.Deleted || d.HostID != 1 || d.Category != Known {
		t.Fatal(d)
	}
	delete(x.bindings, "P")
	if x.resolve(Decision{}, old).Category != Denied {
		t.Fatal("revoked binding")
	}
	if d := x.resolve(Decision{}, &pb.Source{Fingerprint: "A", Name: "vm"}); d.Reason != "incarnation_unconfirmed" {
		t.Fatal(d)
	}
}

func TestAccessSnapshotTrustWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	h := &pb.AccessHeader{IssuedMs: now.UnixMilli(), ExpiresMs: now.Add(access.TTL).UnixMilli()}
	for _, limit := range []time.Time{now.Add(access.TTL), now.Add(8 * time.Second)} {
		edge := limit.Add(-access.Skew)
		if !valid(h, edge.Add(-1), limit) || valid(h, edge, limit) || valid(h, edge.Add(1), limit) || valid(h, now.Add(-3*time.Second), limit) {
			t.Fatal(limit)
		}
	}
	h.ExpiresMs++
	if valid(h, now, now.Add(time.Minute)) {
		t.Fatal("long TTL")
	}
}

func TestHistoricalGrantReference(t *testing.T) {
	h := &pb.AccessHeader{Schema: access.CompactSchema, Revision: 1, Epoch: 1, Installation: "site", PolicyHash: make([]byte, 32), Challenge: make([]byte, 32)}
	var b access.Builder
	for _, row := range []*pb.AccessRow{
		{Hostid: 1, Name: "vm", Revision: 1},
		{Kind: pb.AccessRow_BINDING, ProxyId: 7, Fingerprint: "proxy"},
		{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: 7, ConfigId: "a"},
		{Kind: pb.AccessRow_GRANT, ProxyId: 7, ConfigId: "a", Hostid: 1, Name: "vm"},
		{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: 7, ConfigId: "b", Name: "a"},
	} {
		if err := b.Add(row); err != nil {
			t.Fatal(err)
		}
	}
	frames, err := b.Build(1, h)
	if err != nil {
		t.Fatal(err)
	}
	data, err := access.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	frames, err = access.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	x, err := makeIndex(frames)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		d := x.resolve(Decision{}, &pb.Source{Proxied: true, Fingerprint: "proxy", Name: "vm", ConfigId: id, Hostid: 1})
		if d.Category != Known || d.HostID != 1 {
			t.Fatal(d)
		}
	}
	frames[1].Rows[4].ProxyId = 8
	if _, err := makeIndex(frames); err == nil {
		t.Fatal("cross-proxy grant")
	}
}
