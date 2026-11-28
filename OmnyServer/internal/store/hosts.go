package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// ErrNotFound возвращается, когда запрошенный объект не существует.
var ErrNotFound = errors.New("not found")

// ErrConflict возвращается при конфликте уникальности (например, dedupe_key).
var ErrConflict = errors.New("conflict")

const hostColumns = `hostid, name, visible_name, status, flags, description, proxyid, created_at, updated_at`

func scanHost(row pgx.Row) (model.Host, error) {
	var h model.Host
	err := row.Scan(&h.HostID, &h.Name, &h.VisibleName, &h.Status, &h.Flags, &h.Description, &h.ProxyID, &h.CreatedAt, &h.UpdatedAt)
	return h, err
}

func (p *Postgres) ListHosts(ctx context.Context) ([]model.Host, error) {
	start := time.Now()
	defer p.observeQuery(start)
	rows, err := p.pool.Query(ctx, `SELECT `+hostColumns+` FROM hosts ORDER BY hostid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ListHostsPage возвращает страницу хостов (limit/offset).
func (p *Postgres) ListHostsPage(ctx context.Context, limit, offset int) ([]model.Host, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+hostColumns+` FROM hosts ORDER BY hostid LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// CountHosts возвращает общее количество хостов.
func (p *Postgres) CountHosts(ctx context.Context) (int64, error) {
	var n int64
	err := p.pool.QueryRow(ctx, `SELECT count(*) FROM hosts`).Scan(&n)
	return n, err
}

func (p *Postgres) GetHost(ctx context.Context, id uint64) (model.Host, error) {
	h, err := scanHost(p.pool.QueryRow(ctx, `SELECT `+hostColumns+` FROM hosts WHERE hostid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Host{}, ErrNotFound
	}
	return h, err
}

// Создаёт хост и возвращает его со сгенерированными полями.
func (p *Postgres) CreateHost(ctx context.Context, h model.Host) (model.Host, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO hosts (name, visible_name, status, flags, description)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING hostid, created_at, updated_at`,
		h.Name, h.VisibleName, h.Status, h.Flags, h.Description,
	).Scan(&h.HostID, &h.CreatedAt, &h.UpdatedAt)
	return h, err
}

func (p *Postgres) UpdateHost(ctx context.Context, h model.Host) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE hosts SET name = $1, visible_name = $2, status = $3, flags = $4, description = $5, updated_at = now()
		WHERE hostid = $6`,
		h.Name, h.VisibleName, h.Status, h.Flags, h.Description, h.HostID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteHost(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM hosts WHERE hostid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListGroupNamesByHost возвращает имена групп хостов.
func (p *Postgres) ListGroupNamesByHost(ctx context.Context) (map[uint64][]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT hg.hostid, g.name
		FROM hosts_groups hg
		JOIN hstgrp g ON g.hstgrpid = hg.groupid
		ORDER BY hg.hostid, g.name`)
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
