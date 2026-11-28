package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// UpsertItemStates пакетно обновляет последнее успешное значение элементов.
func (p *Postgres) UpsertItemStates(ctx context.Context, states []model.ItemState) error {
	if len(states) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, s := range states {
		batch.Queue(`
			INSERT INTO item_state (itemid, last_clock) VALUES ($1, $2)
			ON CONFLICT (itemid) DO UPDATE SET last_clock = EXCLUDED.last_clock`,
			s.ItemID, s.LastClock)
	}
	br := p.pool.SendBatch(ctx, batch)
	defer br.Close()
	for range states {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}

// ListItemsWithState возвращает все элементы с их последним временем значения.
func (p *Postgres) ListItemsWithState(ctx context.Context) ([]model.ItemWithState, error) {
	start := time.Now()
	defer p.observeQuery(start)
	rows, err := p.pool.Query(ctx, `
		SELECT i.itemid, i.hostid, i.key_, i.delay, i.status,
		       COALESCE(s.last_clock, 0) AS last_clock
		FROM items i
		LEFT JOIN item_state s ON s.itemid = i.itemid
		WHERE i.hostid IS NOT NULL
		ORDER BY i.hostid, i.itemid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.ItemWithState
	for rows.Next() {
		var it model.ItemWithState
		if err := rows.Scan(&it.ItemID, &it.HostID, &it.Key, &it.Delay, &it.Status, &it.LastClock); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountOpenProblems возвращает количество открытых проблем.
func (p *Postgres) CountOpenProblems(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM problem WHERE r_eventid IS NULL`).Scan(&n)
	return n, err
}

// ListHostProblemCounts возвращает количество открытых проблем по хостам.
// Проблемы привязаны к триггерам (problem.objectid = triggerid), поэтому
// для хоста считаем через functions -> items.
func (p *Postgres) ListHostProblemCounts(ctx context.Context) (map[uint64]model.HostProblemCount, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT i.hostid,
		       COUNT(DISTINCT p.eventid) AS total,
		       COUNT(DISTINCT p.eventid) FILTER (WHERE p.severity >= 4) AS critical
		FROM problem p
		JOIN functions f ON f.triggerid = p.objectid
		JOIN items i ON i.itemid = f.itemid
		WHERE p.r_eventid IS NULL
		GROUP BY i.hostid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[uint64]model.HostProblemCount)
	for rows.Next() {
		var pc model.HostProblemCount
		if err := rows.Scan(&pc.HostID, &pc.Total, &pc.Critical); err != nil {
			return nil, err
		}
		out[pc.HostID] = pc
	}
	return out, rows.Err()
}
