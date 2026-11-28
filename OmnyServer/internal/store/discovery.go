package store

import (
	"context"
	"time"

	"omny.dev/server/internal/model"
)

func (p *Postgres) ListAutoRegRules(ctx context.Context) ([]model.AutoRegRule, error) {
	rows, err := p.pool.Query(ctx, `SELECT autoreg_hostid, host_metadata, host_templateid FROM autoreg_host ORDER BY autoreg_hostid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.AutoRegRule
	for rows.Next() {
		var r model.AutoRegRule
		if err := rows.Scan(&r.AutoRegHostID, &r.HostMetadata, &r.HostTemplateID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateAutoRegRule(ctx context.Context, r model.AutoRegRule) (model.AutoRegRule, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO autoreg_host (host_metadata, host_templateid) VALUES ($1, $2)
		RETURNING autoreg_hostid`,
		r.HostMetadata, r.HostTemplateID).Scan(&r.AutoRegHostID)
	return r, err
}

func (p *Postgres) ListDiscoveryRules(ctx context.Context) ([]model.DiscoveryRule, error) {
	rows, err := p.pool.Query(ctx, `SELECT druleid, name, iprange, delay, status FROM discovery_rule ORDER BY druleid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.DiscoveryRule
	for rows.Next() {
		var r model.DiscoveryRule
		if err := rows.Scan(&r.DRuleID, &r.Name, &r.IPRange, &r.Delay, &r.Status); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateDiscoveryRule(ctx context.Context, r model.DiscoveryRule) (model.DiscoveryRule, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO discovery_rule (name, iprange, delay, status) VALUES ($1, $2, $3, $4)
		RETURNING druleid`,
		r.Name, r.IPRange, r.Delay, r.Status).Scan(&r.DRuleID)
	return r, err
}

// Записывает состояние доступности (up/down) обнаруженного хоста.
func (p *Postgres) UpsertDiscoveredHost(ctx context.Context, druleID uint64, ip string, up bool) error {
	status := 0
	if up {
		status = 1
	}
	now := time.Now().Unix()
	_, err := p.pool.Exec(ctx, `
		INSERT INTO dhosts (druleid, ip, status, lastup, lastdown)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (druleid, ip) DO UPDATE SET
			status = EXCLUDED.status,
			lastup = CASE WHEN EXCLUDED.status = 1 THEN EXCLUDED.lastup ELSE dhosts.lastup END,
			lastdown = CASE WHEN EXCLUDED.status = 0 THEN EXCLUDED.lastdown ELSE dhosts.lastdown END`,
		druleID, ip, status, boolInt(up, now), boolInt(!up, now))
	return err
}

func boolInt(b bool, v int64) int64 {
	if b {
		return v
	}
	return 0
}

func (p *Postgres) ListDiscoveredHosts(ctx context.Context) ([]model.DiscoveredHost, error) {
	rows, err := p.pool.Query(ctx, `SELECT dhostid, druleid, ip, status, lastup, lastdown FROM dhosts ORDER BY dhostid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.DiscoveredHost
	for rows.Next() {
		var h model.DiscoveredHost
		if err := rows.Scan(&h.DHostID, &h.DRuleID, &h.IP, &h.Status, &h.LastUp, &h.LastDown); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
