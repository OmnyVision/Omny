package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

const itemColumns = `itemid, COALESCE(hostid, 0) AS hostid, name, key_, type, value_type, delay, history, trends, units, status, params, headers, preprocessing, auth_ref, timeout, retries, proxy_id, master_itemid, security_profile_id, templateid, created_at, updated_at`

func scanItem(row pgx.Row) (model.Item, error) {
	var it model.Item
	var params, headers, preprocessing []byte
	err := row.Scan(&it.ItemID, &it.HostID, &it.Name, &it.Key, &it.Type, &it.ValueType, &it.Delay, &it.History, &it.Trends, &it.Units, &it.Status, &params, &headers, &preprocessing, &it.AuthRef, &it.Timeout, &it.Retries, &it.ProxyID, &it.MasterItemID, &it.SecurityProfileID, &it.TemplateID, &it.CreatedAt, &it.UpdatedAt)
	if err != nil {
		return it, err
	}
	if it.Params, err = unmarshalJSONB(params); err != nil {
		return it, err
	}
	if it.Headers, err = unmarshalJSONB(headers); err != nil {
		return it, err
	}
	if it.Preprocessing, err = unmarshalPreprocessing(preprocessing); err != nil {
		return it, err
	}
	return it, nil
}

func marshalPreprocessing(steps []model.PreprocessingStep) ([]byte, error) {
	if steps == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(steps)
}

func unmarshalPreprocessing(b []byte) ([]model.PreprocessingStep, error) {
	if len(b) == 0 {
		return []model.PreprocessingStep{}, nil
	}
	var steps []model.PreprocessingStep
	if err := json.Unmarshal(b, &steps); err != nil {
		return nil, err
	}
	return steps, nil
}

func (p *Postgres) ListItems(ctx context.Context) ([]model.Item, error) {
	start := time.Now()
	defer p.observeQuery(start)
	rows, err := p.pool.Query(ctx, `SELECT `+itemColumns+` FROM items ORDER BY itemid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListItemsPage возвращает страницу элементов (limit/offset).
func (p *Postgres) ListItemsPage(ctx context.Context, limit, offset int) ([]model.Item, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+itemColumns+` FROM items ORDER BY itemid LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountItems возвращает общее количество элементов.
func (p *Postgres) CountItems(ctx context.Context) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM items`).Scan(&n)
	return n, err
}

func (p *Postgres) ListItemsByHost(ctx context.Context, hostID uint64) ([]model.Item, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+itemColumns+` FROM items WHERE hostid = $1 ORDER BY itemid`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListItemsByTemplate возвращает элементы, определённые шаблоном (items.templateid).
func (p *Postgres) ListItemsByTemplate(ctx context.Context, templateID uint64) ([]model.Item, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+itemColumns+` FROM items WHERE templateid = $1 ORDER BY itemid`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (p *Postgres) GetItem(ctx context.Context, id uint64) (model.Item, error) {
	it, err := scanItem(p.pool.QueryRow(ctx, `SELECT `+itemColumns+` FROM items WHERE itemid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Item{}, ErrNotFound
	}
	return it, err
}

// Создаёт элемент данных и возвращает его со сгенерированными полями.
func (p *Postgres) CreateItem(ctx context.Context, it model.Item) (model.Item, error) {
	return createItem(ctx, p.pool, it)
}

func createItem(ctx context.Context, q stateQueries, it model.Item) (model.Item, error) {
	params, err := marshalJSONB(it.Params)
	if err != nil {
		return it, err
	}
	headers, err := marshalJSONB(it.Headers)
	if err != nil {
		return it, err
	}
	preprocessing, err := marshalPreprocessing(it.Preprocessing)
	if err != nil {
		return it, err
	}
	err = q.QueryRow(ctx, `
		INSERT INTO items (hostid, name, key_, type, value_type, delay, history, trends, units, status, params, headers, preprocessing, auth_ref, timeout, retries, proxy_id, master_itemid, security_profile_id, templateid)
		VALUES (NULLIF($1, 0), $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
		RETURNING itemid, created_at, updated_at`,
		it.HostID, it.Name, it.Key, it.Type, it.ValueType, it.Delay, it.History, it.Trends, it.Units, it.Status, params, headers, preprocessing, it.AuthRef, it.Timeout, it.Retries, it.ProxyID, it.MasterItemID, it.SecurityProfileID, it.TemplateID,
	).Scan(&it.ItemID, &it.CreatedAt, &it.UpdatedAt)
	return it, err
}

func (p *Postgres) UpdateItem(ctx context.Context, it model.Item) error {
	params, err := marshalJSONB(it.Params)
	if err != nil {
		return err
	}
	headers, err := marshalJSONB(it.Headers)
	if err != nil {
		return err
	}
	preprocessing, err := marshalPreprocessing(it.Preprocessing)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE items SET hostid = NULLIF($1, 0), name = $2, key_ = $3, type = $4, value_type = $5, delay = $6, history = $7, trends = $8, units = $9, status = $10, params = $11, headers = $12, preprocessing = $13, auth_ref = $14, timeout = $15, retries = $16, proxy_id = $17, master_itemid = $18, security_profile_id = $19, templateid = $20, updated_at = now()
		WHERE itemid = $21`,
		it.HostID, it.Name, it.Key, it.Type, it.ValueType, it.Delay, it.History, it.Trends, it.Units, it.Status, params, headers, preprocessing, it.AuthRef, it.Timeout, it.Retries, it.ProxyID, it.MasterItemID, it.SecurityProfileID, it.TemplateID, it.ItemID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteItem(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM items WHERE itemid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
