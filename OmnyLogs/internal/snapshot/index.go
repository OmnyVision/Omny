package snapshot

import (
	"context"
	"crypto/tls"
	"time"

	"omny.dev/pkg/protocol"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
)

type Category string

const (
	Unknown Category = "unknown"
	Denied  Category = "denied"
	Known   Category = "known" // Deleted still precludes a new write.
)

type Decision struct {
	Category     Category
	Reason       string
	HostID       int64
	HostRevision int64
	Deleted      bool
	Generation   int64
	Until        time.Time
}

// Identity must come from the verified source transport. Delegation without
// the original credential lifetime is insufficient for a local positive.
type Identity struct {
	fingerprint string
	notAfter    time.Time
}

func VerifiedIdentity(state tls.ConnectionState) Identity {
	limit, err := access.ChainLimit(state, time.Now())
	if err != nil {
		return Identity{}
	}
	return Identity{protocol.VerifiedFingerprint(state), limit}
}

type rule struct{ fp, name string }
type assignment struct {
	id     int64
	config string
}

type index struct {
	hosts         map[int64]*pb.AccessRow
	deleted       map[string]*pb.AccessRow
	names         map[string]*pb.AccessRow
	ingest, agent map[rule]bool
	bindings      map[string]int64
	history       map[assignment]map[int64]string
}

func makeIndex(frames []*pb.AccessFrame) (*index, error) {
	h := frames[0].Header
	x := &index{hosts: map[int64]*pb.AccessRow{}, names: map[string]*pb.AccessRow{}, bindings: map[string]int64{}, history: map[assignment]map[int64]string{}}
	if h.RestrictAgent {
		x.agent = map[rule]bool{}
	}
	if h.RestrictIngest {
		x.ingest = map[rule]bool{}
	}
	aliases := map[assignment]bool{}
	var latest int64
	for _, p := range frames {
		for _, r := range p.Rows {
			k := assignment{r.ProxyId, r.ConfigId}
			switch r.Kind {
			case pb.AccessRow_HOST:
				if r.Hostid <= 0 || r.Name == "" || r.Revision <= 0 || x.hosts[r.Hostid] != nil || !r.Deleted && x.names[r.Name] != nil {
					return nil, access.ErrInvalid
				}
				latest = max(latest, r.Revision)
				x.hosts[r.Hostid] = r
				if r.Deleted {
					if x.deleted == nil {
						x.deleted = make(map[string]*pb.AccessRow)
					}
					if r.Revision > x.deleted[r.Name].GetRevision() {
						x.deleted[r.Name] = r
					}
				} else {
					x.names[r.Name] = r
				}
			case pb.AccessRow_INGEST, pb.AccessRow_AGENT:
				m := x.ingest
				if r.Kind == pb.AccessRow_AGENT {
					m = x.agent
				}
				key := rule{r.Fingerprint, r.Name}
				if m == nil || m[key] {
					return nil, access.ErrInvalid
				}
				m[key] = true
			case pb.AccessRow_BINDING:
				if r.ProxyId <= 0 || r.Fingerprint == "" || x.bindings[r.Fingerprint] != 0 {
					return nil, access.ErrInvalid
				}
				x.bindings[r.Fingerprint] = r.ProxyId
			case pb.AccessRow_ASSIGNMENT:
				if k.id <= 0 || k.config == "" || x.history[k] != nil {
					return nil, access.ErrInvalid
				}
				if r.Name != "" {
					ref := assignment{k.id, r.Name}
					if h.Schema != access.CompactSchema || x.history[ref] == nil || aliases[ref] {
						return nil, access.ErrInvalid
					}
					aliases[k] = true
					x.history[k] = x.history[ref]
				} else {
					x.history[k] = map[int64]string{}
				}
			case pb.AccessRow_GRANT:
				if aliases[k] || x.history[k] == nil || r.Hostid <= 0 || r.Name == "" || x.history[k][r.Hostid] != "" {
					return nil, access.ErrInvalid
				}
				x.history[k][r.Hostid] = r.Name
			default:
				return nil, access.ErrInvalid
			}
		}
	}
	if latest != h.Revision {
		return nil, access.ErrInvalid
	}
	return x, nil
}

func (d Decision) host(h *pb.AccessRow) Decision {
	d.Category = Known
	d.Reason = "active"
	d.HostID = h.GetHostid()
	d.HostRevision = h.GetRevision()
	d.Deleted = h == nil || h.Deleted
	if d.Deleted {
		d.Reason = "deleted"
	}
	return d
}

func (x *index) resolve(d Decision, s *pb.Source) Decision {
	d.Category = Denied
	d.Reason = "source_mismatch"
	key := rule{s.Fingerprint, s.Name}
	owner := x.bindings[s.Fingerprint]
	if s.Name == "" || s.Hostid < 0 || x.ingest != nil && !x.ingest[key] {
		return d
	}
	if s.Proxied {
		if owner == 0 || s.Hostid == 0 || s.ConfigId == "" {
			return d
		}
		grants := x.history[assignment{owner, s.ConfigId}]
		if grants == nil {
			d.Category = Unknown
			d.Reason = "assignment_unavailable"
			return d
		}
		if grants[s.Hostid] != s.Name {
			return d
		}
		return d.host(x.hosts[s.Hostid])
	}
	if owner != 0 || s.Hostid != 0 || s.ConfigId != "" || x.agent != nil && s.Fingerprint != "" && !x.agent[key] {
		return d
	}
	h := x.names[s.Name]
	if h == nil {
		if tombstone := x.deleted[s.Name]; tombstone != nil {
			return d.host(tombstone)
		}
		d.Category, d.Reason = Unknown, "host_unconfirmed"
		return d
	}
	if h.GetReused() {
		d.Category = Unknown
		d.Reason = "incarnation_unconfirmed"
		return d
	}
	return d.host(h)
}

func (r *Reader) LookupLocal(ctx context.Context, id int64) Decision {
	if id <= 0 {
		return Decision{Category: Unknown, Reason: "invalid_host"}
	}
	x, d := r.current(ctx)
	if x == nil {
		return d
	}
	return d.host(x.hosts[id])
}

func (r *Reader) ResolveLocal(ctx context.Context, s *pb.Source, identity Identity) Decision {
	if identity.fingerprint == "" || identity.fingerprint != s.GetFingerprint() {
		return Decision{Category: Unknown, Reason: "identity_unverified"}
	}
	x, d := r.current(ctx)
	if x == nil {
		return d
	}
	if identity.notAfter.Before(d.Until) {
		d.Until = identity.notAfter
	}
	if !r.now().Add(access.Skew).Before(d.Until) {
		d.Reason = "identity_expired"
		return d
	}
	return x.resolve(d, s)
}
