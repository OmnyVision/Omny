package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// ErrUsersExist означает, что bootstrap уже выполнен (пользователи существуют).
var ErrUsersExist = errors.New("users already exist")

// bootstrapLockKey — ключ advisory-блокировки для атомарного создания первого пользователя.
const bootstrapLockKey = 0x0a6e79 // "omny"

// CreateFirstUser атомарно создаёт первого пользователя. Если пользователи уже
// существуют, возвращает ErrUsersExist. Гонка конкурентных bootstrap-запросов
// исключается advisory-блокировкой уровня транзакции.
func (p *Postgres) CreateFirstUser(ctx context.Context, u model.User) (model.User, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return u, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapLockKey); err != nil {
		return u, err
	}

	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return u, err
	}
	if count > 0 {
		return u, ErrUsersExist
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO users (username, passwd, role, status) VALUES ($1, $2, $3, $4)
		RETURNING userid`,
		u.Username, u.Password, u.Role, u.Status).Scan(&u.UserID)
	if err != nil {
		return u, err
	}

	if err := tx.Commit(ctx); err != nil {
		return u, err
	}
	return u, nil
}

func (p *Postgres) CreateUser(ctx context.Context, u model.User) (model.User, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO users (username, passwd, role, status) VALUES ($1, $2, $3, $4)
		RETURNING userid`,
		u.Username, u.Password, u.Role, u.Status).Scan(&u.UserID)
	return u, err
}

func (p *Postgres) GetUserByUsername(ctx context.Context, username string) (model.User, error) {
	var u model.User
	err := p.pool.QueryRow(ctx, `
		SELECT userid, username, passwd, role, status FROM users WHERE username = $1`, username,
	).Scan(&u.UserID, &u.Username, &u.Password, &u.Role, &u.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	return u, err
}

// Возвращает всех пользователей без хешей паролей.
func (p *Postgres) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := p.pool.Query(ctx, `SELECT userid, username, role, status FROM users ORDER BY userid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.User
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.UserID, &u.Username, &u.Role, &u.Status); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (p *Postgres) AddAuditLog(ctx context.Context, e model.AuditLogEntry) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO auditlog (userid, clock, action, resourcetype, resourceid, details)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		e.UserID, e.Clock, e.Action, e.ResourceType, e.ResourceID, e.Details)
	return err
}

// Возвращает последние записи журнала аудита.
func (p *Postgres) ListAuditLog(ctx context.Context) ([]model.AuditLogEntry, error) {
	rows, err := p.pool.Query(ctx, `SELECT auditid, userid, clock, action, resourcetype, resourceid, details FROM auditlog ORDER BY auditid DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.AuditLogEntry
	for rows.Next() {
		var e model.AuditLogEntry
		if err := rows.Scan(&e.AuditID, &e.UserID, &e.Clock, &e.Action, &e.ResourceType, &e.ResourceID, &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
