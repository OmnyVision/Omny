package outbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const (
	skipLimit      = 1024
	historyVersion = 2 // 0: original schema, 1: importing, 2: trigger owns accounting
	skipReasons    = "('generation_missing_or_truncated','copytruncate_rewrite','rotation_order_unknown','rotation_gap','incomplete_rotated_line','line_too_large','record_too_large')"
)

// Keep the five-column interface for older writers. Diagnostic fields may be
// omitted, but the keys in cursor and cursor_fingerprint are never shortened.
const normalizeSkip = `UPDATE skips SET
	source=CASE WHEN length(CAST(source AS BLOB))<=512 THEN source END,
	generation=CASE WHEN length(CAST(generation AS BLOB))<=128 THEN generation END,
	reason=CASE WHEN length(CAST(reason AS BLOB))<=128 THEN reason ELSE 'other' END`

var errHistoryVersion = errors.New("unsupported outbox history version")

func historySchema(ctx context.Context, conn *sql.Conn) error {
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > historyVersion {
		return fmt.Errorf("%w: %d", errHistoryVersion, version)
	}
	if version != 0 {
		// Never silently replace a lost aggregate with an empty counter.
		var valid bool
		err := conn.QueryRowContext(ctx, `SELECT
			EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='skip_totals')
			AND EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='skips')
			AND EXISTS(SELECT 1 FROM sqlite_master WHERE type='trigger' AND name='count_skip')=?`, version == historyVersion).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return errors.New("inconsistent skip history schema")
		}
	}
	return nil
}

// The sum of the imported groups plus the rows still in skips is invariant
// until the final transaction keeps the tail and installs the insert trigger.
func migrateSkips(ctx context.Context, conn *sql.Conn, bound bool) error {
	for {
		done, err := importSkips(ctx, conn, bound)
		if err != nil {
			return fmt.Errorf("migrate skip history: %w", err)
		}
		if done {
			return nil
		}
	}
}

func importSkips(ctx context.Context, conn *sql.Conn, bound bool) (bool, error) {
	tx, err := beginWrite(ctx, conn)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// Serialize importers, including the version check and the last batch.
	if _, err := tx.ExecContext(ctx, "UPDATE skip_totals SET n=n WHERE 0"); err != nil {
		return false, err
	}
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return false, err
	}
	switch version {
	case historyVersion:
		return true, commitWrite(ctx, tx)
	case 0, 1:
	default:
		return false, errHistoryVersion
	}
	var tail, last sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT min(rowid) FROM
		(SELECT rowid FROM skips ORDER BY rowid DESC LIMIT ?)`, skipLimit).Scan(&tail); err != nil {
		return false, err
	}
	if tail.Valid && !bound {
		return true, commitWrite(ctx, tx)
	}
	if err := tx.QueryRowContext(ctx, `SELECT max(rowid) FROM
		(SELECT rowid FROM skips WHERE rowid<? ORDER BY rowid LIMIT ?)`, tail, skipLimit).Scan(&last); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO skip_totals(reason,n)
		SELECT CASE WHEN reason IN `+skipReasons+` THEN reason ELSE 'other' END,count(*)
		FROM skips WHERE rowid<=coalesce(?,9223372036854775807) GROUP BY 1
		ON CONFLICT(reason) DO UPDATE SET n=n+excluded.n`, last)
	if err != nil {
		return false, err
	}
	if last.Valid {
		if _, err = tx.ExecContext(ctx, "DELETE FROM skips WHERE rowid<=?", last); err == nil && version == 0 {
			_, err = tx.ExecContext(ctx, "PRAGMA user_version=1")
		}
	} else {
		_, err = tx.ExecContext(ctx, normalizeSkip+";"+fmt.Sprintf(`
		CREATE TRIGGER count_skip AFTER INSERT ON skips BEGIN
			INSERT INTO skip_totals(reason,n)
			VALUES(CASE WHEN NEW.reason IN `+skipReasons+` THEN NEW.reason ELSE 'other' END,1)
			ON CONFLICT(reason) DO UPDATE SET n=n+1;
			`+normalizeSkip+` WHERE rowid=NEW.rowid AND
                (length(CAST(NEW.source AS BLOB))>512 OR length(CAST(NEW.generation AS BLOB))>128
                 OR length(CAST(NEW.reason AS BLOB))>128);
			DELETE FROM skips WHERE rowid=(SELECT min(rowid) FROM skips)
				AND (SELECT count(*) FROM skips)>%d;
		END;
		PRAGMA user_version=%d;`, skipLimit, historyVersion))
	}
	if err != nil {
		return false, err
	}
	return !last.Valid, commitWrite(ctx, tx)
}
