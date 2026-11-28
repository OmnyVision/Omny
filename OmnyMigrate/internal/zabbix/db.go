package zabbix

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"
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

// SourceID excludes credentials and identifies the database and schema used for the export.
func (d *DB) SourceID(ctx context.Context) (string, error) {
	var db, schema, version string
	var oid uint32
	err := d.pool.QueryRow(ctx, `SELECT current_database(),current_schema(),current_setting('server_version_num'),oid FROM pg_database WHERE datname=current_database()`).Scan(&db, &schema, &version, &oid)
	if err != nil {
		return "", err
	}
	c := d.pool.Config().ConnConfig
	data, _ := json.Marshal([]any{c.Host, c.Port, db, oid, schema, version})
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// Export writes an immutable numbered-by-line snapshot of both tables in one MVCC transaction.
// Equal positions are ordered by value. Identical rows retain their full multiplicity.
func (d *DB) Export(ctx context.Context, from, till int64, w io.Writer) error {
	tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	enc := json.NewEncoder(w)
	for _, table := range []string{"history", "history_uint"} {
		kind := 0
		if table == "history_uint" {
			kind = 3
		}
		// Names are constants and bounds are typed integers. DECLARE does not accept bind parameters.
		query := fmt.Sprintf(`DECLARE export_rows NO SCROLL CURSOR FOR SELECT itemid,clock,ns,value::text AS numeric_text FROM %s WHERE clock >= %d AND clock < %d ORDER BY clock,ns,itemid,value,(value::text) COLLATE "C"`, table, from, till)
		if _, err = tx.Exec(ctx, query); err != nil {
			return err
		}
		for {
			rows, err := tx.Query(ctx, "FETCH FORWARD 1000 FROM export_rows")
			if err != nil {
				return err
			}
			n := 0
			for rows.Next() {
				var v ZHistory
				v.ValueType = kind
				if err := rows.Scan(&v.ItemID, &v.Clock, &v.NS, &v.Value); err != nil {
					rows.Close()
					return err
				}
				if err := enc.Encode(v); err != nil {
					rows.Close()
					return err
				}
				n++
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if n < 1000 {
				break
			}
		}
		if _, err = tx.Exec(ctx, "CLOSE export_rows"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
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
