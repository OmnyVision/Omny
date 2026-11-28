package store

import (
	"context"
	"embed"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"omny.dev/server/internal/metrics"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Postgres реализует Store поверх PostgreSQL + TimescaleDB.
type Postgres struct {
	pool    *pgxpool.Pool
	metrics *metrics.Registry
}

// SetMetrics подключает реестр метрик для наблюдения за пулом и запросами.
func (p *Postgres) SetMetrics(m *metrics.Registry) { p.metrics = m }

// PoolStats — снимок состояния пула соединений.
type PoolStats struct {
	Acquired     int64
	Total        int64
	Idle         int64
	Max          int64
	WaitCount    int64
	WaitDuration time.Duration
}

// PoolStats возвращает текущее состояние пула соединений.
func (p *Postgres) PoolStats() PoolStats {
	s := p.pool.Stat()
	return PoolStats{
		Acquired:     int64(s.AcquiredConns()),
		Total:        int64(s.TotalConns()),
		Idle:         int64(s.IdleConns()),
		Max:          int64(s.MaxConns()),
		WaitCount:    int64(s.EmptyAcquireCount()),
		WaitDuration: s.AcquireDuration(),
	}
}

// observeQuery фиксирует латентность запроса к БД.
func (p *Postgres) observeQuery(start time.Time) {
	if p.metrics != nil {
		p.metrics.ObserveQuery(time.Since(start))
	}
}

// NewPostgres подключается к базе данных, проверяет соединение и применяет миграции.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	p := &Postgres{pool: pool}
	if err := p.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return p, nil
}

func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// Close освобождает пул соединений.
func (p *Postgres) Close() {
	p.pool.Close()
}

func (p *Postgres) migrate(ctx context.Context) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	const migrationLock int64 = -61797028
	if _, err = conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return err
	}
	defer func() {
		unlock, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := conn.Exec(unlock, `SELECT pg_advisory_unlock($1)`, migrationLock); err != nil {
			conn.Conn().Close(unlock)
		}
	}()
	_, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`)
	if err != nil {
		return err
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}

	var versions []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if name := e.Name(); strings.HasSuffix(name, ".up.sql") {
			versions = append(versions, strings.TrimSuffix(name, ".up.sql"))
		}
	}
	sort.Strings(versions)

	for _, v := range versions {
		var exists bool
		if err := conn.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = $1)`, v,
		).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}

		up, err := migrationsFS.ReadFile("migrations/" + v + ".up.sql")
		if err != nil {
			return err
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(up)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply %s: %w", v, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, v); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}
