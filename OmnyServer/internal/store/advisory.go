package store

import (
	"context"
	"time"
)

// TryAdvisoryLock пытается захватить advisory lock (неблокирующе).
// Возвращает false, если lock уже удерживается другим worker'ом.
func (p *Postgres) TryAdvisoryLock(ctx context.Context, key int64) (bool, error) {
	start := time.Now()
	defer p.observeQuery(start)
	var acquired bool
	err := p.pool.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&acquired)
	return acquired, err
}

// UnlockAdvisoryLock освобождает advisory lock.
func (p *Postgres) UnlockAdvisoryLock(ctx context.Context, key int64) error {
	start := time.Now()
	defer p.observeQuery(start)
	_, err := p.pool.Exec(ctx, `SELECT pg_advisory_unlock($1)`, key)
	return err
}
