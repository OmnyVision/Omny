package store

import "context"

// DBStat — размер и состояние одной гипертаблицы TimescaleDB.
type DBStat struct {
	Name             string
	TotalBytes       int64
	Chunks           int64
	CompressedChunks int64
}

// DBStats возвращает размер, число чанков и число сжатых чанков по гипертаблицам.
func (p *Postgres) DBStats(ctx context.Context) ([]DBStat, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT h.hypertable_name,
		       hypertable_size(format('%I.%I', h.hypertable_schema, h.hypertable_name)) AS total_bytes,
		       (SELECT count(*) FROM timescaledb_information.chunks c WHERE c.hypertable_name = h.hypertable_name) AS chunks,
		       (SELECT count(*) FROM timescaledb_information.chunks c WHERE c.hypertable_name = h.hypertable_name AND c.is_compressed) AS compressed_chunks
		FROM timescaledb_information.hypertables h
		ORDER BY h.hypertable_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DBStat
	for rows.Next() {
		var s DBStat
		if err := rows.Scan(&s.Name, &s.TotalBytes, &s.Chunks, &s.CompressedChunks); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
