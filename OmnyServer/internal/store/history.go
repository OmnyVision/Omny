package store

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/model"
)

// Записывает значения в нужную таблицу history* в зависимости от типа значения.
func (p *Postgres) InsertHistory(ctx context.Context, values []model.HistoryValue) error {
	start := time.Now()
	defer p.observeQuery(start)

	if len(values) == 0 {
		return nil
	}

	batch := &pgx.Batch{}
	for _, v := range values {
		if err := queueHistory(batch, v, ""); err != nil {
			return err
		}
	}
	queueTrendHours(batch, values)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	ids := make([]int64, len(values))
	for i, v := range values {
		ids[i] = int64(v.ItemID)
	}
	if _, err := tx.Exec(ctx, "SELECT itemid FROM items WHERE itemid=ANY($1) ORDER BY itemid FOR SHARE", ids); err != nil {
		return err
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	if err := queueDependents(ctx, tx, values, nil, 0, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Подготовка строки истории в пакете PostgreSQL.
func queueHistory(batch *pgx.Batch, v model.HistoryValue, sampleID string) error {
	logTime := v.Timestamp
	if logTime == 0 {
		logTime = v.Clock
	}
	switch v.ValueType {
	case model.ValueTypeFloat:
		f, err := strconv.ParseFloat(v.Value, 64)
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO history (itemid, clock, ns, value, sample_id) VALUES ($1, $2, $3, $4, NULLIF($5,''))`,
			v.ItemID, v.Clock, v.NS, f, sampleID)

	case model.ValueTypeUint:
		u, err := strconv.ParseUint(v.Value, 10, 63)
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO history_uint (itemid, clock, ns, value, sample_id) VALUES ($1, $2, $3, $4, NULLIF($5,''))`,
			v.ItemID, v.Clock, v.NS, u, sampleID)

	case model.ValueTypeStr:
		batch.Queue(`INSERT INTO history_str (itemid, clock, ns, value, sample_id) VALUES ($1, $2, $3, $4, NULLIF($5,''))`,
			v.ItemID, v.Clock, v.NS, v.Value, sampleID)

	case model.ValueTypeLog:
		batch.Queue(`INSERT INTO history_log (itemid, clock, ns, value, logeventid, severity, source, timestamp, sample_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9,''))`,
			v.ItemID, v.Clock, v.NS, v.Value, v.LogEventID, v.Severity, v.Source, logTime, sampleID)

	case model.ValueTypeText:
		batch.Queue(`INSERT INTO history_text (itemid, clock, ns, value, sample_id) VALUES ($1, $2, $3, $4, NULLIF($5,''))`,
			v.ItemID, v.Clock, v.NS, v.Value, sampleID)

	default:
		return errors.New("invalid value type")
	}
	return nil
}

// GetLatestValue возвращает последнее значение элемента (любого типа).
func (p *Postgres) GetLatestValue(ctx context.Context, itemID uint64) (string, error) {
	var value string
	err := p.pool.QueryRow(ctx, `
		SELECT value FROM (
			SELECT value::text AS value, clock FROM history WHERE itemid = $1
			UNION ALL SELECT value::text, clock FROM history_uint WHERE itemid = $1
			UNION ALL SELECT value, clock FROM history_str WHERE itemid = $1
			UNION ALL SELECT value, clock FROM history_text WHERE itemid = $1
			UNION ALL SELECT value, clock FROM history_log WHERE itemid = $1
		) t ORDER BY clock DESC LIMIT 1`, itemID).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return value, err
}

// Возвращает числовую историю (float и unsigned) за указанный период.
func (p *Postgres) QueryHistory(ctx context.Context, itemIDs []uint64, from, till int64) ([]model.HistoryValue, error) {
	start := time.Now()
	defer p.observeQuery(start)

	rows, err := p.pool.Query(ctx, `
		SELECT itemid, clock, ns, value::text, 0::int AS value_type
		FROM history WHERE itemid = ANY($1) AND clock BETWEEN $2 AND $3
		UNION ALL
		SELECT itemid, clock, ns, value::text, 3::int AS value_type
		FROM history_uint WHERE itemid = ANY($1) AND clock BETWEEN $2 AND $3
		ORDER BY clock, ns`, itemIDs, from, till)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.HistoryValue
	for rows.Next() {
		var v model.HistoryValue
		if err := rows.Scan(&v.ItemID, &v.Clock, &v.NS, &v.Value, &v.ValueType); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) ImportDestination(ctx context.Context) (string, error) {
	var id string
	err := p.pool.QueryRow(ctx, "SELECT id::text FROM import_destination WHERE singleton").Scan(&id)
	return id, err
}
func (p *Postgres) HistorySummary(ctx context.Context, item uint64, from, till int64) (api.HistorySummary, error) {
	rows, err := p.pool.Query(ctx, `SELECT kind,clock,ns,v FROM (
 SELECT 0 AS kind,clock,ns,value::text AS v,value AS float_value,NULL::bigint AS uint_value FROM history WHERE itemid=$1 AND clock >= $2 AND clock < $3
 UNION ALL SELECT 3,clock,ns,value::text,NULL,value FROM history_uint WHERE itemid=$1 AND clock >= $2 AND clock < $3
 ) s ORDER BY kind,clock,ns,float_value,uint_value,v COLLATE "C"`, item, from, till)
	if err != nil {
		return api.HistorySummary{}, err
	}
	defer rows.Close()
	d := api.NewHistoryDigest()
	for rows.Next() {
		var kind int
		var clock, ns int64
		var value string
		if err := rows.Scan(&kind, &clock, &ns, &value); err != nil {
			return api.HistorySummary{}, err
		}
		if err := d.Add(kind, clock, ns, value); err != nil {
			return api.HistorySummary{}, err
		}
	}
	return d.Summary(), rows.Err()
}
