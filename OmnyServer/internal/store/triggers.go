package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

const triggerColumns = `triggerid, description, expression, priority, status, url, templateid, tags, created_at, updated_at`

func scanTrigger(row pgx.Row) (model.Trigger, error) {
	var t model.Trigger
	var tagsRaw []byte
	err := row.Scan(&t.TriggerID, &t.Description, &t.Expression, &t.Priority, &t.Status, &t.URL, &t.TemplateID, &tagsRaw, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	t.Tags, err = unmarshalTags(tagsRaw)
	return t, err
}

// marshalTags сериализует map tag->value в jsonb-массив [{"tag":...,"value":...}].
func marshalTags(tags map[string]string) ([]byte, error) {
	type tagEntry struct {
		Tag   string `json:"tag"`
		Value string `json:"value"`
	}
	entries := make([]tagEntry, 0, len(tags))
	for k, v := range tags {
		entries = append(entries, tagEntry{Tag: k, Value: v})
	}
	if len(entries) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(entries)
}

// unmarshalTags десериализует jsonb-массив [{"tag":...,"value":...}] в map.
func unmarshalTags(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	var entries []struct {
		Tag   string `json:"tag"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		out[e.Tag] = e.Value
	}
	return out, nil
}

func (p *Postgres) ListTriggers(ctx context.Context) ([]model.Trigger, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+triggerColumns+` FROM triggers ORDER BY triggerid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Trigger
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) GetTrigger(ctx context.Context, id uint64) (model.Trigger, error) {
	t, err := scanTrigger(p.pool.QueryRow(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE triggerid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Trigger{}, ErrNotFound
	}
	return t, err
}

func (p *Postgres) CreateTrigger(ctx context.Context, t model.Trigger) (model.Trigger, error) {
	tags, err := marshalTags(t.Tags)
	if err != nil {
		return t, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO triggers (description, expression, priority, status, url, templateid, tags)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING triggerid, created_at, updated_at`,
		t.Description, t.Expression, t.Priority, t.Status, t.URL, t.TemplateID, tags,
	).Scan(&t.TriggerID, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (p *Postgres) UpdateTrigger(ctx context.Context, t model.Trigger) error {
	tags, err := marshalTags(t.Tags)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE triggers SET description = $1, expression = $2, priority = $3, status = $4, url = $5, templateid = $6, tags = $7, updated_at = now()
		WHERE triggerid = $8`,
		t.Description, t.Expression, t.Priority, t.Status, t.URL, t.TemplateID, tags, t.TriggerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteTrigger(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM triggers WHERE triggerid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetTriggerTags возвращает теги триггера (tag -> value) из jsonb.
func (p *Postgres) GetTriggerTags(ctx context.Context, triggerID uint64) (map[string]string, error) {
	return (AlertQueries{p.pool}).GetTriggerTags(ctx, triggerID)
}

func (p AlertQueries) GetTriggerTags(ctx context.Context, triggerID uint64) (map[string]string, error) {
	var raw []byte
	err := p.pool.QueryRow(ctx, `SELECT tags FROM triggers WHERE triggerid = $1`, triggerID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var tags []struct {
		Tag   string `json:"tag"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &tags); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(tags))
	for _, t := range tags {
		out[t.Tag] = t.Value
	}
	return out, nil
}

// GetHostIDByTrigger возвращает hostid первого элемента, связанного с триггером.
func (p *Postgres) GetHostIDByTrigger(ctx context.Context, triggerID uint64) (uint64, error) {
	return (AlertQueries{p.pool}).GetHostIDByTrigger(ctx, triggerID)
}

func (p AlertQueries) GetHostIDByTrigger(ctx context.Context, triggerID uint64) (uint64, error) {
	id, _, err := p.triggerHost(ctx, triggerID)
	return id, err
}

func (p AlertQueries) triggerHost(ctx context.Context, triggerID uint64) (uint64, string, error) {
	var id uint64
	var name *string
	err := p.pool.QueryRow(ctx, `
		SELECT i.hostid, h.name
		FROM functions f JOIN items i ON i.itemid = f.itemid
		LEFT JOIN hosts h ON h.hostid = i.hostid
		WHERE f.triggerid = $1 AND i.hostid IS NOT NULL
		ORDER BY f.functionid LIMIT 1`, triggerID).Scan(&id, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	if err != nil {
		return 0, "", err
	}
	if id == 0 || name == nil {
		return 0, "", ErrConflict
	}
	return id, *name, nil
}

// ListTriggersByTemplate возвращает триггеры, определённые шаблоном.
func (p *Postgres) ListTriggersByTemplate(ctx context.Context, templateID uint64) ([]model.Trigger, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+triggerColumns+` FROM triggers WHERE templateid = $1 ORDER BY triggerid`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Trigger
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Связывает триггер с элементом данных (для обратного поиска).
func (p *Postgres) AddTriggerFunction(ctx context.Context, triggerID, itemID uint64, name string) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO functions (triggerid, itemid, name)
		VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`,
		triggerID, itemID, name)
	return err
}

// Возвращает триггеры, ссылающиеся на указанный элемент данных.
func (p *Postgres) ListTriggersByItem(ctx context.Context, itemID uint64) ([]model.Trigger, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT t.triggerid, t.description, t.expression, t.priority, t.status, t.url, t.templateid, t.tags, t.created_at, t.updated_at
		FROM triggers t
		JOIN functions f ON f.triggerid = t.triggerid
		WHERE f.itemid = $1
		ORDER BY t.triggerid`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Trigger
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
