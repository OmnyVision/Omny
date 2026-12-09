package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	pb "omny.dev/proto/logs/v1"
)

// claimOwners runs in the caller's transaction. The second statement sees owners
// committed by concurrent inserts that ON CONFLICT waited for at READ COMMITTED.
func claimOwners(ctx context.Context, tx pgx.Tx, ids, kinds []string) (map[string]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO sample_owners(sample_id,kind)
 SELECT id,k FROM unnest($1::text[],$2::text[]) AS u(id,k) ORDER BY id ON CONFLICT DO NOTHING`, ids, kinds)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, "SELECT sample_id,kind FROM sample_owners WHERE sample_id=ANY($1)", ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := make(map[string]string, len(ids))
	for rows.Next() {
		var id, k string
		if err := rows.Scan(&id, &k); err != nil {
			return nil, err
		}
		owners[id] = k
	}
	return owners, rows.Err()
}
func claimSampleKinds(ctx context.Context, tx pgx.Tx, samples []Sample) error {
	var ids, kinds []string
	for _, s := range samples {
		if s.ID == "" || s.Reason != "" {
			continue
		}
		kind := "metric"
		if s.Log != nil {
			kind = "vm_log"
		}
		ids = append(ids, s.ID)
		kinds = append(kinds, kind)
	}
	owners, err := claimOwners(ctx, tx, ids, kinds)
	if err != nil {
		return err
	}
	for i, s := range samples {
		if s.ID != "" && s.Reason == "" && ((s.Log != nil) != (owners[s.ID] == "vm_log")) {
			samples[i].Reason = "sample_id_conflict"
		}
	}
	return nil
}
func (p *Postgres) ClaimLogs(ctx context.Context, ids []string) ([]string, error) {
	var conflicts []string
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var frozen bool
		if err := tx.QueryRow(ctx, "SELECT mode='paused' AND hold_host_deletes FROM logs_route WHERE singleton FOR SHARE").Scan(&frozen); err != nil {
			return err
		}
		if frozen {
			return errors.New("log ID allocation paused for migration")
		}
		kinds := make([]string, len(ids))
		for i := range kinds {
			kinds[i] = "vm_log"
		}
		owners, err := claimOwners(ctx, tx, ids, kinds)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if owners[id] != "vm_log" {
				conflicts = append(conflicts, id)
			}
		}
		return nil
	})
	return conflicts, err
}

func (p *Postgres) LogHost(ctx context.Context, id int64, name string) (*pb.Host, error) {
	sql := "SELECT hostid,name,deleted,revision FROM logs_host_events WHERE hostid=$1 ORDER BY revision DESC LIMIT 1"
	var key any = id
	if id == 0 {
		key = name
		sql = `SELECT e.hostid,e.name,e.deleted,e.revision FROM hosts h
 JOIN LATERAL (SELECT * FROM logs_host_events WHERE hostid=h.hostid ORDER BY revision DESC LIMIT 1) e ON true WHERE h.name=$1`
	}
	var h pb.Host
	err := p.pool.QueryRow(ctx, sql, key).Scan(&h.Hostid, &h.Name, &h.Deleted, &h.Revision)
	if err == pgx.ErrNoRows {
		return &pb.Host{Deleted: true}, nil
	}
	return &h, err
}
func (p *Postgres) LogChanges(ctx context.Context, after int64) (*pb.ChangesPage, error) {
	page := new(pb.ChangesPage)
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT revision FROM logs_catalog_version").Scan(&page.HighWater); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT hostid,name,deleted,revision FROM logs_host_events WHERE revision>$1 ORDER BY revision LIMIT 256", after)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			h := new(pb.Host)
			if err := rows.Scan(&h.Hostid, &h.Name, &h.Deleted, &h.Revision); err != nil {
				return err
			}
			page.Events = append(page.Events, h)
		}
		return rows.Err()
	})
	return page, err
}
