package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// --- Template versions ---

func scanTemplateVersion(row pgx.Row) (model.TemplateVersion, error) {
	var v model.TemplateVersion
	var cfg []byte
	err := row.Scan(&v.VersionID, &v.TemplateID, &v.Version, &v.Status, &cfg, &v.CreatedAt)
	if err != nil {
		return v, err
	}
	v.Config, err = unmarshalJSONB(cfg)
	return v, err
}

func (p *Postgres) ListTemplateVersions(ctx context.Context, templateID uint64) ([]model.TemplateVersion, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT versionid, templateid, version, status, config, created_at
		FROM template_versions WHERE templateid = $1 ORDER BY version DESC`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TemplateVersion
	for rows.Next() {
		v, err := scanTemplateVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) GetTemplateVersion(ctx context.Context, templateID uint64, version int) (model.TemplateVersion, error) {
	v, err := scanTemplateVersion(p.pool.QueryRow(ctx, `
		SELECT versionid, templateid, version, status, config, created_at
		FROM template_versions WHERE templateid = $1 AND version = $2`, templateID, version))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.TemplateVersion{}, ErrNotFound
	}
	return v, err
}

func (p *Postgres) CreateTemplateVersion(ctx context.Context, v model.TemplateVersion) (model.TemplateVersion, error) {
	cfg, err := marshalJSONB(v.Config)
	if err != nil {
		return v, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO template_versions (templateid, version, status, config)
		VALUES ($1, $2, $3, $4)
		RETURNING versionid, created_at`,
		v.TemplateID, v.Version, v.Status, cfg).Scan(&v.VersionID, &v.CreatedAt)
	return v, err
}

// UpdateTemplateVersionStatus меняет статус версии.
func (p *Postgres) UpdateTemplateVersionStatus(ctx context.Context, templateID uint64, version int, status string) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE template_versions SET status = $1 WHERE templateid = $2 AND version = $3`,
		status, templateID, version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetPublishedTemplateVersion возвращает текущую опубликованную версию шаблона.
func (p *Postgres) GetPublishedTemplateVersion(ctx context.Context, templateID uint64) (model.TemplateVersion, error) {
	v, err := scanTemplateVersion(p.pool.QueryRow(ctx, `
		SELECT versionid, templateid, version, status, config, created_at
		FROM template_versions WHERE templateid = $1 AND status = 'published'
		ORDER BY version DESC LIMIT 1`, templateID))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.TemplateVersion{}, ErrNotFound
	}
	return v, err
}

// ArchiveTemplateVersions помечает все версии шаблона, кроме указанной, как archived.
func (p *Postgres) ArchiveTemplateVersions(ctx context.Context, templateID uint64, exceptVersion int) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE template_versions SET status = 'archived'
		WHERE templateid = $1 AND version <> $2`, templateID, exceptVersion)
	return err
}

// --- Template macros ---

func (p *Postgres) ListTemplateMacros(ctx context.Context, templateID uint64) ([]model.TemplateMacro, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT templatemacroid, templateid, macro, value
		FROM template_macros WHERE templateid = $1 ORDER BY macro`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TemplateMacro
	for rows.Next() {
		var m model.TemplateMacro
		if err := rows.Scan(&m.TemplateMacroID, &m.TemplateID, &m.Macro, &m.Value); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetTemplateMacro вставляет или обновляет макрос шаблона.
func (p *Postgres) SetTemplateMacro(ctx context.Context, templateID uint64, macro, value string) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO template_macros (templateid, macro, value) VALUES ($1, $2, $3)
		ON CONFLICT (templateid, macro) DO UPDATE SET value = EXCLUDED.value`,
		templateID, macro, value)
	return err
}

// DeleteTemplateMacro удаляет макрос шаблона.
func (p *Postgres) DeleteTemplateMacro(ctx context.Context, templateID uint64, macro string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM template_macros WHERE templateid = $1 AND macro = $2`, templateID, macro)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Template links (inheritance) ---

func (p *Postgres) ListTemplateLinks(ctx context.Context, templateID uint64) ([]model.TemplateLink, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT linkid, templateid, parent_templateid
		FROM template_links WHERE templateid = $1 ORDER BY linkid`, templateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TemplateLink
	for rows.Next() {
		var l model.TemplateLink
		if err := rows.Scan(&l.LinkID, &l.TemplateID, &l.ParentTemplateID); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (p *Postgres) LinkParentTemplate(ctx context.Context, templateID, parentTemplateID uint64) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO template_links (templateid, parent_templateid) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, templateID, parentTemplateID)
	return err
}

func (p *Postgres) UnlinkParentTemplate(ctx context.Context, templateID, parentTemplateID uint64) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM template_links WHERE templateid = $1 AND parent_templateid = $2`,
		templateID, parentTemplateID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListTemplateChildren(ctx context.Context, parentTemplateID uint64) ([]model.TemplateLink, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT linkid, templateid, parent_templateid
		FROM template_links WHERE parent_templateid = $1 ORDER BY linkid`, parentTemplateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TemplateLink
	for rows.Next() {
		var l model.TemplateLink
		if err := rows.Scan(&l.LinkID, &l.TemplateID, &l.ParentTemplateID); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
