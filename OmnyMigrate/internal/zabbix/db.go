package zabbix

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DB читает конфигурацию и историю из PostgreSQL-базы Zabbix.
type DB struct {
	pool *pgxpool.Pool
}

// NewDB подключается к PostgreSQL-базе Zabbix.
func NewDB(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{pool: pool}, nil
}

// Close освобождает пул соединений.
func (d *DB) Close() { d.pool.Close() }

type ZHost struct {
	HostID uint64
	Host   string
	Name   string
	Status int
}

type ZItem struct {
	ItemID    uint64
	HostID    uint64
	Name      string
	Key       string
	Type      int
	ValueType int
	Delay     string
	History   string
	Trends    string
	Units     string
	Status    int
}

type ZTrigger struct {
	TriggerID   uint64
	Description string
	Expression  string
	Priority    int
	Status      int
}

type ZHistory struct {
	ItemID    uint64
	Clock     int64
	NS        int64
	Value     string
	ValueType int
}

func (d *DB) ListHosts(ctx context.Context) ([]ZHost, error) {
	rows, err := d.pool.Query(ctx, `SELECT hostid, host, name, status FROM hosts ORDER BY hostid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ZHost
	for rows.Next() {
		var h ZHost
		if err := rows.Scan(&h.HostID, &h.Host, &h.Name, &h.Status); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (d *DB) ListItems(ctx context.Context) ([]ZItem, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT itemid, hostid, name, key_, type, value_type, delay, history, trends, units, status
		FROM items ORDER BY itemid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ZItem
	for rows.Next() {
		var it ZItem
		if err := rows.Scan(&it.ItemID, &it.HostID, &it.Name, &it.Key, &it.Type, &it.ValueType, &it.Delay, &it.History, &it.Trends, &it.Units, &it.Status); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (d *DB) ListTriggers(ctx context.Context) ([]ZTrigger, error) {
	rows, err := d.pool.Query(ctx, `SELECT triggerid, description, expression, priority, status FROM triggers ORDER BY triggerid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ZTrigger
	for rows.Next() {
		var t ZTrigger
		if err := rows.Scan(&t.TriggerID, &t.Description, &t.Expression, &t.Priority, &t.Status); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// QueryHistory возвращает историю Zabbix (float и unsigned) за указанный интервал времени.
func (d *DB) QueryHistory(ctx context.Context, from, till int64) ([]ZHistory, error) {
	rows, err := d.pool.Query(ctx, `
		SELECT itemid, clock, ns, value::text, 0::int AS value_type
		FROM history WHERE clock BETWEEN $1 AND $2
		UNION ALL
		SELECT itemid, clock, ns, value::text, 3::int AS value_type
		FROM history_uint WHERE clock BETWEEN $1 AND $2
		ORDER BY clock, ns`, from, till)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ZHistory
	for rows.Next() {
		var h ZHistory
		if err := rows.Scan(&h.ItemID, &h.Clock, &h.NS, &h.Value, &h.ValueType); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// CountHistory возвращает количество строк истории за указанный интервал времени.
func (d *DB) CountHistory(ctx context.Context, from, till int64) (int64, error) {
	var n int64
	err := d.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM history WHERE clock BETWEEN $1 AND $2)
		     + (SELECT count(*) FROM history_uint WHERE clock BETWEEN $1 AND $2)`,
		from, till).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// EnsureSchema создаёт минимальную схему, похожую на Zabbix, для тестов.
func (d *DB) EnsureSchema(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS hosts (
			hostid bigint PRIMARY KEY, host text NOT NULL, name text NOT NULL DEFAULT '', status integer NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS items (
			itemid bigint PRIMARY KEY, hostid bigint NOT NULL, name text NOT NULL, key_ text NOT NULL,
			type integer NOT NULL DEFAULT 0, value_type integer NOT NULL DEFAULT 0,
			delay text NOT NULL DEFAULT '60', history text NOT NULL DEFAULT '90d', trends text NOT NULL DEFAULT '365d',
			units text NOT NULL DEFAULT '', status integer NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS triggers (
			triggerid bigint PRIMARY KEY, description text NOT NULL, expression text NOT NULL,
			priority integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS history (
			itemid bigint NOT NULL, clock bigint NOT NULL, ns integer NOT NULL DEFAULT 0, value double precision NOT NULL
		);
		CREATE TABLE IF NOT EXISTS history_uint (
			itemid bigint NOT NULL, clock bigint NOT NULL, ns integer NOT NULL DEFAULT 0, value bigint NOT NULL
		)`))
	return err
}
