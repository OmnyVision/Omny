package store

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"omny.dev/proto/access"
	pb "omny.dev/proto/logs/v1"
	proxy "omny.dev/proto/proxy/v1"
)

// AccessCut serializes issuance and activation. A concurrent UPDATE can cause
// serialization failure, in which case the next poll takes a fresh cut.
func (p *Postgres) AccessCut(ctx context.Context, h *pb.AccessHeader, b *access.Builder, limit time.Time) (int64, error) {
	var gen int64
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL synchronous_commit=on"); err != nil {
			return err
		}
		var now time.Time
		err := tx.QueryRow(ctx, `UPDATE logs_access_authority SET generation=generation+1, epoch=$1, policy_hash=$2
 WHERE singleton AND (epoch<$1 OR (epoch=$1 AND policy_hash=$2))
 RETURNING generation,transaction_timestamp(),(SELECT installation_id::text FROM logs_route WHERE singleton),
 (SELECT revision FROM logs_catalog_version WHERE singleton)`, h.Epoch, h.PolicyHash).Scan(&gen, &now, &h.Installation, &h.Revision)
		if err != nil {
			return err
		}
		h.IssuedMs = now.UnixMilli()
		h.ExpiresMs = min(now.Add(access.TTL).UnixMilli(), limit.UnixMilli())
		rows, err := tx.Query(ctx, `WITH latest AS (SELECT DISTINCT ON(hostid) * FROM logs_host_events ORDER BY hostid,revision DESC)
 SELECT e.hostid,e.name,e.revision,e.deleted,coalesce(h.proxyid,0),
 EXISTS(SELECT FROM logs_host_events old WHERE old.name=e.name AND old.hostid<>e.hostid),
 (e.deleted AND h.hostid IS NULL OR NOT e.deleted AND e.name=h.name)
 FROM latest e FULL JOIN hosts h USING(hostid) ORDER BY e.hostid`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r := new(pb.AccessRow)
			var valid bool
			if err = rows.Scan(&r.Hostid, &r.Name, &r.Revision, &r.Deleted, &r.ProxyId, &r.Reused, &valid); err != nil {
				return err
			}
			if !valid || r.Hostid <= 0 || r.Revision > h.Revision {
				return access.ErrInvalid
			}
			if err = b.Add(r); err != nil {
				return err
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT proxy_id, config_id, CASE WHEN length(body)<=$1 THEN body END FROM proxy_snapshots ORDER BY proxy_id, config_id COLLATE "C"`, access.MaxBytes)
		if err != nil {
			return err
		}
		defer rows.Close()
		budget := 64 << 20
		for rows.Next() {
			var id int64
			var key string
			var raw []byte
			if err = rows.Scan(&id, &key, &raw); err != nil {
				return err
			}
			budget -= len(raw)
			if raw == nil || budget < 0 {
				return access.ErrLimit
			}
			if err = project(b, id, key, raw); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	return gen, err
}

func project(b *access.Builder, id int64, key string, raw []byte) error {
	var c proxy.ProxyConfig
	if id <= 0 || key == "" || proto.Unmarshal(raw, &c) != nil || c.ConfigId != key {
		return access.ErrInvalid
	}
	if err := b.Add(&pb.AccessRow{Kind: pb.AccessRow_ASSIGNMENT, ProxyId: id, ConfigId: key}); err != nil {
		return err
	}
	seen := map[uint64]bool{}
	for _, host := range c.Hosts {
		if host.Hostid == 0 || host.Hostid > math.MaxInt64 || seen[host.Hostid] || host.Name == "" {
			return access.ErrInvalid
		}
		seen[host.Hostid] = true
		if host.AcceptsLogs {
			if err := b.Add(&pb.AccessRow{Kind: pb.AccessRow_GRANT, ProxyId: id, ConfigId: key, Hostid: int64(host.Hostid), Name: host.Name}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Postgres) AccessCurrent(ctx context.Context, h *pb.AccessHeader) bool {
	var ok bool
	return p.pool.QueryRow(ctx, `SELECT epoch=$1 AND policy_hash=$2 AND clock_timestamp()<to_timestamp($3::double precision/1000)
 FROM logs_access_authority WHERE singleton`, h.Epoch, h.PolicyHash, h.ExpiresMs).Scan(&ok) == nil && ok
}
