// Transfers legacy VM logs between separate PostgreSQL databases.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type relation struct{ target, source, columns, key, keyType string }

var relations = []relation{
	{"log_hosts", "(SELECT DISTINCT ON(hostid) hostid,deleted,revision FROM logs_host_events ORDER BY hostid,revision DESC) h", "hostid,deleted,revision", "hostid", "bigint"},
	{"vm_logs", "vm_logs", "logid,hostid,source,clock,ns,severity,message,sample_id", "logid", "bigint"},
	{"log_receipts", "(SELECT * FROM ingest_receipts WHERE value_type=-1) r", "sample_id,payload_hash,source_address,value_type,committed_at", "sample_id", "text"},
}

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}
type row struct{ key, data string }

func page(ctx context.Context, q queryer, r relation, source bool, after *string, limit int) ([]row, error) {
	table := r.target
	if source {
		table = r.source
	}
	key := r.key
	if r.keyType == "text" {
		key += " COLLATE \"C\""
	}
	var args = []any{limit}
	where := ""
	if after != nil {
		where = fmt.Sprintf(" WHERE %s > $2::%s", key, r.keyType)
		args = append(args, *after)
	}
	sql := fmt.Sprintf("SELECT %s::text,to_jsonb(v)::text FROM (SELECT %s FROM %s%s ORDER BY %s LIMIT $1) v ORDER BY v.%s", r.key, r.columns, table, where, key, key)
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	const maxPageBytes = 4 << 20
	var result []row
	bytes := 0
	for rows.Next() {
		var v row
		if err := rows.Scan(&v.key, &v.data); err != nil {
			return nil, err
		}
		if len(result) > 0 && bytes+len(v.data) > maxPageBytes {
			break
		}
		result = append(result, v)
		bytes += len(v.data)
	}
	return result, rows.Err()
}

func open(ctx context.Context, env string) (*pgx.Conn, error) {
	dsn := os.Getenv(env)
	if dsn == "" {
		return nil, fmt.Errorf("set %s", env)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid %s", env)
	}
	cfg.RuntimeParams["timezone"] = "UTC"
	cfg.RuntimeParams["datestyle"] = "ISO, YMD"
	cfg.RuntimeParams["bytea_output"] = "hex"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("cannot connect using %s", env)
	}
	return conn, nil
}

type counts struct{ Logs, Anonymous, Receipts, ReceiptsWithoutPayload, InvalidOwners, MissingReceipts, DuplicateIDs int64 }

func inventory(ctx context.Context, q queryer) (counts, error) {
	var c counts
	err := q.QueryRow(ctx, `SELECT count(*), count(*) FILTER(WHERE sample_id IS NULL),
 (SELECT count(*) FROM ingest_receipts WHERE value_type=-1),
 (SELECT count(*) FROM ingest_receipts r WHERE value_type=-1 AND NOT EXISTS(SELECT FROM vm_logs l WHERE l.sample_id=r.sample_id)),
 (SELECT count(*) FROM ingest_receipts r WHERE value_type=-1 AND NOT EXISTS(SELECT FROM sample_owners o WHERE o.sample_id=r.sample_id AND kind='vm_log')),
 count(*) FILTER(WHERE sample_id IS NOT NULL AND NOT EXISTS(SELECT FROM ingest_receipts r WHERE r.sample_id=l.sample_id AND value_type=-1)),
 count(sample_id)-count(DISTINCT sample_id) FROM vm_logs l`).Scan(&c.Logs, &c.Anonymous, &c.Receipts, &c.ReceiptsWithoutPayload, &c.InvalidOwners, &c.MissingReceipts, &c.DuplicateIDs)
	return c, err
}

func storePage(ctx context.Context, tx pgx.Tx, r relation, records []row) error {
	data := make([]string, len(records))
	for i, v := range records {
		data[i] = v.data
	}
	sql := fmt.Sprintf("INSERT INTO %s (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM jsonb_populate_recordset(NULL::%s,$1::jsonb) ON CONFLICT (%s) DO NOTHING", r.target, r.columns, r.columns, r.target, r.key)
	raw := "[" + strings.Join(data, ",") + "]"
	if _, err := tx.Exec(ctx, sql, raw); err != nil {
		return err
	}
	var equal bool
	sql = fmt.Sprintf("SELECT NOT EXISTS(SELECT %s FROM jsonb_populate_recordset(NULL::%s,$1::jsonb) EXCEPT SELECT %s FROM %s WHERE %s BETWEEN $2 AND $3)", r.columns, r.target, r.columns, r.target, r.key)
	if r.keyType == "text" {
		sql = strings.Replace(sql, "WHERE sample_id BETWEEN", "WHERE sample_id COLLATE \"C\" BETWEEN", 1)
	}
	if err := tx.QueryRow(ctx, sql, raw, records[0].key, records[len(records)-1].key).Scan(&equal); err != nil {
		return err
	}
	if !equal {
		return fmt.Errorf("%s contains conflicting existing rows", r.target)
	}
	return nil
}

func copyRelation(ctx context.Context, src pgx.Tx, dst *pgx.Conn, r relation, run string, size int) error {
	var after *string
	var number int64
	err := dst.QueryRow(ctx, "SELECT last_key,page FROM logs_transfer_pages WHERE run_id=$1 AND relation_name=$2 ORDER BY page DESC LIMIT 1", run, r.target).Scan(&after, &number)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	for {
		rows, err := page(ctx, src, r, true, after, size)
		if err != nil || len(rows) == 0 {
			return err
		}
		number++
		last := rows[len(rows)-1].key
		sum := sha256.New()
		for _, v := range rows {
			fmt.Fprintln(sum, v.data)
		}
		err = pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
			if err := checkGate(ctx, tx); err != nil {
				return err
			}
			if err := storePage(ctx, tx, r, rows); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO logs_transfer_pages VALUES($1,$2,$3,$4,$5,$6,$7)", run, r.target, rows[0].key, last, len(rows), fmt.Sprintf("%x", sum.Sum(nil)), number)
			return err
		})
		if err != nil {
			return err
		}
		after = &last
	}
}
func checkGate(ctx context.Context, tx pgx.Tx) error {
	var paused bool
	if err := tx.QueryRow(ctx, "SELECT paused FROM logs_transfer_gate WHERE singleton FOR SHARE").Scan(&paused); err != nil {
		return err
	}
	if !paused {
		return errors.New("destination writer must be paused")
	}
	return nil
}
func verifyRows(ctx context.Context, src, dst pgx.Tx, size int, tables []relation) error {
	for _, r := range tables {
		var after *string
		for {
			a, err := page(ctx, src, r, true, after, size)
			if err != nil {
				return err
			}
			b, err := page(ctx, dst, r, false, after, size)
			if err != nil {
				return err
			}
			if !slices.Equal(a, b) {
				return fmt.Errorf("verification mismatch in %s", r.target)
			}
			if len(a) == 0 {
				break
			}
			after = &a[len(a)-1].key
		}
	}
	return nil
}

func run(ctx context.Context) error {
	if len(os.Args) < 2 {
		return errors.New("expected snapshot, inventory, copy or verify")
	}
	mode := os.Args[1]
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	snapshot := fs.String("snapshot", "", "exported PostgreSQL snapshot")
	id := fs.String("run-id", "", "transfer identifier")
	size := fs.Int("page-size", 500, "rows per page")
	if err := fs.Parse(os.Args[2:]); err != nil {
		return err
	}
	if !slices.Contains([]string{"snapshot", "inventory", "copy", "verify", "rollback-verify", "rollback-apply"}, mode) || *size < 1 || *size > 5000 || fs.NArg() != 0 {
		return errors.New("invalid arguments")
	}
	source, err := open(ctx, "LOGS_TRANSFER_SOURCE")
	if err != nil {
		return err
	}
	defer source.Close(ctx)
	if mode == "rollback-verify" || mode == "rollback-apply" {
		logs, err := open(ctx, "LOGS_TRANSFER_DESTINATION")
		if err != nil {
			return err
		}
		defer logs.Close(ctx)
		return rollback(ctx, source, logs, *size, mode == "rollback-apply")
	}
	src, err := source.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer src.Rollback(ctx)
	if *snapshot != "" {
		if !regexp.MustCompile("^[0-9A-Fa-f]+-[0-9A-Fa-f]+-[0-9]+$").MatchString(*snapshot) {
			return errors.New("invalid snapshot identifier")
		}
		if _, err := src.Exec(ctx, "SET TRANSACTION SNAPSHOT '"+*snapshot+"'"); err != nil {
			return err
		}
	}
	if mode == "snapshot" {
		var token string
		if err := src.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&token); err != nil {
			return err
		}
		fmt.Println(token)
		<-ctx.Done()
		return nil
	}
	c, err := inventory(ctx, src)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(c); err != nil {
		return err
	}
	if mode == "inventory" {
		return nil
	}
	if *snapshot == "" || *id == "" {
		return errors.New("copy and verify require -snapshot and -run-id")
	}
	if c.InvalidOwners+c.MissingReceipts+c.DuplicateIDs != 0 {
		return errors.New("invalid source inventory")
	}
	var frozen bool
	var revision, seq, maxID int64
	var called bool
	var identity, origin string
	err = src.QueryRow(ctx, `SELECT mode='paused' AND hold_host_deletes AND NOT retention_enabled,
 (SELECT revision FROM logs_catalog_version),(SELECT last_value FROM vm_logs_logid_seq),(SELECT is_called FROM vm_logs_logid_seq),
 coalesce((SELECT max(logid) FROM vm_logs),0),current_database()||':'||pg_current_snapshot()::text,installation_id::text FROM logs_route WHERE singleton`).Scan(&frozen, &revision, &seq, &called, &maxID, &identity, &origin)
	if err != nil {
		return err
	}
	if !frozen {
		return errors.New("source requires paused route, disabled log retention and host deletion barrier")
	}
	identity = origin + ":" + *snapshot + ":" + identity
	dst, err := open(ctx, "LOGS_TRANSFER_DESTINATION")
	if err != nil {
		return err
	}
	defer dst.Close(ctx)
	var locked bool
	if err := dst.QueryRow(ctx, "SELECT pg_try_advisory_lock(684551015)").Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errors.New("another transfer is active")
	}
	if mode == "copy" {
		if err := pgx.BeginFunc(ctx, dst, func(tx pgx.Tx) error {
			if err := checkGate(ctx, tx); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO logs_transfer_runs(run_id,snapshot,origin) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", *id, identity, origin)
			return err
		}); err != nil {
			return err
		}
	}
	var saved string
	if err := dst.QueryRow(ctx, "SELECT snapshot FROM logs_transfer_runs WHERE run_id=$1", *id).Scan(&saved); err != nil {
		return err
	}
	if saved != identity {
		return errors.New("checkpoint belongs to another snapshot")
	}
	if mode == "copy" {
		if _, err := dst.Exec(ctx, "UPDATE logs_transfer_gate SET installed_run=NULL WHERE singleton AND paused"); err != nil {
			return err
		}
		for _, r := range relations {
			if err := copyRelation(ctx, src, dst, r, *id, *size); err != nil {
				return err
			}
		}
	}
	return pgx.BeginTxFunc(ctx, dst, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if err := checkGate(ctx, tx); err != nil {
			return err
		}
		if err := verifyRows(ctx, src, tx, *size, relations); err != nil {
			return err
		}
		if maxID >= seq {
			seq = maxID
			called = true
		}
		var destRevision, destSeq int64
		var destCalled bool
		if err := tx.QueryRow(ctx, "SELECT revision,last_value,is_called FROM logs_sync CROSS JOIN vm_logs_logid_seq WHERE singleton").Scan(&destRevision, &destSeq, &destCalled); err != nil {
			return err
		}
		if mode == "copy" {
			if destRevision > revision {
				return errors.New("destination catalogue ahead of snapshot")
			}
			if _, err := tx.Exec(ctx, "UPDATE logs_sync SET revision=$1 WHERE singleton", revision); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE logs_transfer_gate SET installed_run=$1 WHERE singleton", *id); err != nil {
				return err
			}
			if seq > destSeq || seq == destSeq && called && !destCalled {
				_, err := tx.Exec(ctx, "SELECT setval('vm_logs_logid_seq',$1,$2)", seq, called)
				return err
			}
		} else if destRevision != revision || destSeq < seq || destSeq == seq && called && !destCalled {
			return errors.New("sequence or catalogue cursor mismatch")
		}
		return nil
	})
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			fmt.Fprintf(os.Stderr, "PostgreSQL %s: %s\n", pg.Code, pg.Message)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
