package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

const templateColumns = `templateid, name, description, created_at, updated_at`

func scanTemplate(row pgx.Row) (model.Template, error) {
	var t model.Template
	err := row.Scan(&t.TemplateID, &t.Name, &t.Description, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (p *Postgres) ListTemplates(ctx context.Context) ([]model.Template, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+templateColumns+` FROM templates ORDER BY templateid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Template
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) GetTemplate(ctx context.Context, id uint64) (model.Template, error) {
	t, err := scanTemplate(p.pool.QueryRow(ctx, `SELECT `+templateColumns+` FROM templates WHERE templateid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Template{}, ErrNotFound
	}
	return t, err
}

func (p *Postgres) CreateTemplate(ctx context.Context, t model.Template) (model.Template, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO templates (name, description) VALUES ($1, $2)
		RETURNING templateid, created_at, updated_at`,
		t.Name, t.Description).Scan(&t.TemplateID, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (p *Postgres) DeleteTemplate(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM templates WHERE templateid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) LinkTemplate(ctx context.Context, hostID, templateID uint64) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO hosts_templates (hostid, templateid) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, hostID, templateID)
	return err
}

func (p *Postgres) UnlinkTemplate(ctx context.Context, hostID, templateID uint64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM hosts_templates WHERE hostid = $1 AND templateid = $2`, hostID, templateID)
	return err
}

func (p *Postgres) ListHostTemplates(ctx context.Context, hostID uint64) ([]model.Template, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT t.templateid, t.name, t.description, t.created_at, t.updated_at
		FROM templates t JOIN hosts_templates ht ON ht.templateid = t.templateid
		WHERE ht.hostid = $1 ORDER BY t.templateid`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Template
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListTemplateNamesByHost возвращает имена шаблонов, привязанных к хостам.
func (p *Postgres) ListTemplateNamesByHost(ctx context.Context) (map[uint64][]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT ht.hostid, t.name
		FROM hosts_templates ht
		JOIN templates t ON t.templateid = ht.templateid
		ORDER BY ht.hostid, t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[uint64][]string)
	for rows.Next() {
		var hostID uint64
		var name string
		if err := rows.Scan(&hostID, &name); err != nil {
			return nil, err
		}
		out[hostID] = append(out[hostID], name)
	}
	return out, rows.Err()
}
