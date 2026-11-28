package store

import (
	"context"
	"strconv"
	"time"

	"omny.dev/server/internal/model"
)

// MaterializeTemplateItems копирует элементы шаблона на хост (идемпотентно).
// Каждый материализованный элемент помечается params._template_id, чтобы его
// можно было удалить при отвязке шаблона. Возвращает число созданных элементов.
func (p *Postgres) MaterializeTemplateItems(ctx context.Context, hostID, templateID uint64, items []model.Item) (int, error) {
	start := time.Now()
	defer p.observeQuery(start)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	created := 0
	for _, it := range items {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM items WHERE hostid = $1 AND key_ = $2)`,
			hostID, it.Key).Scan(&exists); err != nil {
			return created, err
		}
		if exists {
			continue
		}

		params, err := marshalJSONB(map[string]any{"_template_id": templateID})
		if err != nil {
			return created, err
		}
		preprocessing, err := marshalPreprocessing(it.Preprocessing)
		if err != nil {
			return created, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO items (hostid, name, key_, type, value_type, delay, history, trends, units, status, params, preprocessing)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10, $11)`,
			hostID, it.Name, it.Key, it.Type, it.ValueType, it.Delay, it.History, it.Trends, it.Units, params, preprocessing); err != nil {
			return created, err
		}
		created++
	}

	if err := tx.Commit(ctx); err != nil {
		return created, err
	}
	return created, nil
}

// RemoveTemplateItems удаляет элементы, материализованные из шаблона на хосте.
// Возвращает число удалённых элементов.
func (p *Postgres) RemoveTemplateItems(ctx context.Context, hostID, templateID uint64) (int, error) {
	start := time.Now()
	defer p.observeQuery(start)

	tag, err := p.pool.Exec(ctx,
		`DELETE FROM items WHERE hostid = $1 AND params->>'_template_id' = $2`,
		hostID, strconv.FormatUint(templateID, 10))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
