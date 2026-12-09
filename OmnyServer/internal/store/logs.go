package store

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// InsertLogs пакетно пишет записи логов ВМ.
func (p *Postgres) InsertLogs(ctx context.Context, entries []model.LogEntry) error {
	start := time.Now()
	defer p.observeQuery(start)

	if len(entries) == 0 {
		return nil
	}

	batch := &pgx.Batch{}
	for _, e := range entries {
		batch.Queue(`INSERT INTO vm_logs (hostid, source, clock, ns, severity, message) VALUES ($1, $2, $3, $4, $5, $6)`,
			e.HostID, e.Source, e.Clock, e.NS, e.Severity, e.Message)
	}
	br := p.pool.SendBatch(ctx, batch)
	defer br.Close()
	for i := 0; i < len(entries); i++ {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}

// QueryLogs возвращает записи логов по хосту/источнику с пагинацией.
// limit капается к 20 на уровне API; здесь принимается как есть.
func (p *Postgres) QueryLogs(ctx context.Context, hostID uint64, source string, from, till int64, limit, offset int) ([]model.LogEntry, int64, error) {
	start := time.Now()
	defer p.observeQuery(start)

	where := "hostid = $1"
	args := []any{hostID}
	n := 1
	if source != "" {
		n++
		where += " AND source = $" + strconv.Itoa(n)
		args = append(args, source)
	}
	if from > 0 {
		n++
		where += " AND clock >= $" + strconv.Itoa(n)
		args = append(args, from)
	}
	if till > 0 {
		n++
		where += " AND clock <= $" + strconv.Itoa(n)
		args = append(args, till)
	}

	var total int64
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vm_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	n++
	limitArg := n
	n++
	offsetArg := n
	args = append(args, limit, offset)

	rows, err := p.pool.Query(ctx, `
		SELECT logid, hostid, source, clock, ns, severity, message
		FROM vm_logs WHERE `+where+`
		ORDER BY clock DESC, logid DESC
		LIMIT $`+strconv.Itoa(limitArg)+` OFFSET $`+strconv.Itoa(offsetArg), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []model.LogEntry
	for rows.Next() {
		var e model.LogEntry
		if err := rows.Scan(&e.LogID, &e.HostID, &e.Source, &e.Clock, &e.NS, &e.Severity, &e.Message); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// DeleteLogsOlderThan удаляет логи старше before (retention).
func (p *Postgres) DeleteLogsOlderThan(ctx context.Context, before int64) error {
	start := time.Now()
	defer p.observeQuery(start)
	_, err := p.pool.Exec(ctx, `DELETE FROM vm_logs WHERE clock < $1 AND (SELECT mode = 'local' AND retention_enabled FROM logs_route WHERE singleton FOR SHARE)`, before)
	return err
}
