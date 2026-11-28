package store

import (
	"context"
	"time"

	"omny.dev/server/internal/model"
)

// Возвращает часовые тренды для указанных элементов данных и периода.
func (p *Postgres) QueryTrends(ctx context.Context, itemIDs []uint64, from, till int64) ([]model.Trend, error) {
	start := time.Now()
	defer p.observeQuery(start)
	rows, err := p.pool.Query(ctx, `
		SELECT itemid, clock, num, value_min, value_avg, value_max, 0::int AS value_type
		FROM trends WHERE itemid = ANY($1) AND clock BETWEEN $2 AND $3
		UNION ALL
		SELECT itemid, clock, num, value_min::double precision, value_avg::double precision, value_max::double precision, 3::int AS value_type
		FROM trends_uint WHERE itemid = ANY($1) AND clock BETWEEN $2 AND $3
		ORDER BY clock`, itemIDs, from, till)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Trend
	for rows.Next() {
		var t model.Trend
		if err := rows.Scan(&t.ItemID, &t.Clock, &t.Num, &t.Min, &t.Avg, &t.Max, &t.ValueType); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
