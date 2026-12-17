package store

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/001_read.sql
var schemaV1 string

//go:embed migrations/002_ingest.sql
var schemaV2 string

//go:embed migrations/003_transfer.sql
var schemaV3 string

//go:embed migrations/004_access_snapshot.sql
var schemaV4 string

//go:embed migrations/005_access_fence.sql
var schemaV5 string

//go:embed migrations/006_id_ownership.sql
var schemaV6 string

//go:embed migrations/007_autonomy.sql
var schemaV7 string

const version = 7
const currentVersionSQL = "SELECT coalesce(max(version),0) FROM logs_schema_version"

func Migrate(ctx context.Context, db *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(684551011)"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS logs_schema_version (version integer PRIMARY KEY)"); err != nil {
			return err
		}
		var v int
		if err := tx.QueryRow(ctx, currentVersionSQL).Scan(&v); err != nil {
			return err
		}
		if v < 0 || v > version {
			return fmt.Errorf("unsupported schema version %d", v)
		}
		for i, sql := range []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7} {
			if i+1 <= v {
				continue
			}
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO logs_schema_version VALUES ($1)", i+1); err != nil {
				return err
			}
		}
		return nil
	})
}

func Ready(ctx context.Context, db *pgxpool.Pool) error {
	var v int
	if err := db.QueryRow(ctx, currentVersionSQL).Scan(&v); err != nil {
		return err
	}
	return checkVersion(v)
}

func checkVersion(v int) error {
	if v != version {
		return fmt.Errorf("expected schema version %d, found %d", version, v)
	}
	return nil
}

type Entry struct {
	LogID    uint64 `json:"logid,omitempty"`
	HostID   uint64 `json:"hostid"`
	Source   string `json:"source"`
	Clock    int64  `json:"clock"`
	NS       int64  `json:"ns,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

type Filter struct {
	HostID        uint64
	Source        string
	From, Till    int64
	Limit, Offset int
}

type Page struct {
	Result []Entry `json:"result"`
	Total  int64   `json:"total"`
}

func QueryLogs(ctx context.Context, db *pgxpool.Pool, f Filter) (Page, error) {
	var p Page
	err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		conditions := " FROM vm_logs l JOIN log_hosts h USING(hostid) WHERE NOT h.deleted AND hostid=$1"
		args := []any{f.HostID}
		add := func(columnOp string, value any) {
			args = append(args, value)
			conditions += fmt.Sprintf(" AND %s $%d", columnOp, len(args))
		}
		if f.Source != "" {
			add("source =", f.Source)
		}
		if f.From > 0 {
			add("clock >=", f.From)
		}
		if f.Till > 0 {
			add("clock <=", f.Till)
		}
		var schemaVersion int
		countSQL := "SELECT count(*), (" + currentVersionSQL + ")" + conditions
		if err := tx.QueryRow(ctx, countSQL, args...).Scan(&p.Total, &schemaVersion); err != nil {
			return err
		}
		if err := checkVersion(schemaVersion); err != nil {
			return err
		}
		if int64(f.Offset) >= p.Total {
			return nil
		}
		sql := "SELECT logid,hostid,source,clock,ns,severity,message" + conditions + fmt.Sprintf(" ORDER BY clock DESC, logid DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		rows, err := tx.Query(ctx, sql, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Entry
			if err := rows.Scan(&e.LogID, &e.HostID, &e.Source, &e.Clock, &e.NS, &e.Severity, &e.Message); err != nil {
				return err
			}
			p.Result = append(p.Result, e)
		}
		return rows.Err()
	})
	return p, err
}
