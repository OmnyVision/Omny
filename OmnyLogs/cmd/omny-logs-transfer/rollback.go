package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Rebuild the legacy log partition in one transaction. Other receipt kinds and
// their owners stay live. The source role here is the temporary rollback role.
func rollback(ctx context.Context, legacy, logs *pgx.Conn, size int, apply bool) error {
	snapshot, err := logs.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer snapshot.Rollback(ctx)
	var locked bool
	if err := snapshot.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(684551015)").Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return errors.New("another transfer is active")
	}
	if err := checkGate(ctx, snapshot); err != nil {
		return err
	}
	var incompatible bool
	if err := snapshot.QueryRow(ctx, `SELECT EXISTS(SELECT FROM log_receipts WHERE octet_length(sample_id)>128)
 OR EXISTS(SELECT FROM vm_logs WHERE octet_length(sample_id)>128)`).Scan(&incompatible); err != nil {
		return err
	}
	if incompatible {
		return errors.New("legacy rollback blocked by extended log IDs")
	}
	tx, err := legacy.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var oldOrigin, newOrigin string
	if err := snapshot.QueryRow(ctx, "SELECT r.origin::text FROM logs_transfer_gate g JOIN logs_transfer_runs r ON r.run_id=g.installed_run WHERE g.singleton").Scan(&newOrigin); err != nil {
		return fmt.Errorf("no completed source transfer: %w", err)
	}
	var paused bool
	if err := tx.QueryRow(ctx, "SELECT mode='paused' AND hold_host_deletes AND NOT retention_enabled,installation_id::text FROM logs_route WHERE singleton FOR UPDATE").Scan(&paused, &oldOrigin); err != nil {
		return err
	}
	if oldOrigin != newOrigin {
		return errors.New("rollback belongs to another installation")
	}
	if !paused {
		return errors.New("rollback requires frozen legacy log route")
	}
	// Freeze catalogue revision, including renames and creates, for this restore.
	var oldRev, newRev int64
	if err := tx.QueryRow(ctx, "SELECT revision FROM logs_catalog_version FOR SHARE").Scan(&oldRev); err != nil {
		return err
	}
	if err := snapshot.QueryRow(ctx, "SELECT revision FROM logs_sync").Scan(&newRev); err != nil {
		return err
	}
	if oldRev != newRev {
		return errors.New("synchronize host catalogue before rollback")
	}
	if err := verifyRows(ctx, tx, snapshot, size, relations[:1]); err != nil {
		return err
	}
	for _, r := range relations[1:] {
		stage := "stage_" + r.target
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+stage+" ON COMMIT DROP AS SELECT "+r.columns+" FROM "+r.source+" WITH NO DATA"); err != nil {
			return err
		}
		var after *string
		for {
			data, err := page(ctx, snapshot, r, false, after, size)
			if err != nil {
				return err
			}
			if len(data) == 0 {
				break
			}
			raw := make([]string, len(data))
			for i, rec := range data {
				raw[i] = rec.data
			}
			if _, err := tx.Exec(ctx, "INSERT INTO "+stage+" SELECT * FROM jsonb_populate_recordset(NULL::"+stage+",$1::jsonb)", "["+strings.Join(raw, ",")+"]"); err != nil {
				return err
			}
			after = &data[len(data)-1].key
		}
		if _, err := tx.Exec(ctx, "ALTER TABLE "+stage+" ADD PRIMARY KEY ("+r.key+")"); err != nil {
			return err
		}
	}
	var valid bool
	if err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM stage_log_receipts r LEFT JOIN sample_owners o USING(sample_id)
 WHERE o.kind IS DISTINCT FROM 'vm_log') AND NOT EXISTS(SELECT FROM stage_vm_logs l WHERE
 (l.sample_id IS NOT NULL AND NOT EXISTS(SELECT FROM stage_log_receipts r WHERE r.sample_id=l.sample_id)))`).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return errors.New("staged logs or ID owners inconsistent")
	}
	// Never re-create payload for a host authoritatively deleted on the legacy server.
	if _, err := tx.Exec(ctx, "DELETE FROM stage_vm_logs l WHERE NOT EXISTS(SELECT FROM hosts h WHERE h.hostid=l.hostid)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE logs_route SET mode='local' WHERE singleton;
 DELETE FROM vm_logs; DELETE FROM ingest_receipts WHERE value_type=-1;
 INSERT INTO ingest_receipts(sample_id,payload_hash,source_address,value_type,committed_at) SELECT * FROM stage_log_receipts;
 INSERT INTO vm_logs(logid,hostid,source,clock,ns,severity,message,sample_id) OVERRIDING SYSTEM VALUE SELECT * FROM stage_vm_logs;
 UPDATE logs_route SET mode='paused' WHERE singleton`); err != nil {
		return err
	}
	for _, r := range relations[1:] {
		staged := "SELECT " + r.columns + " FROM stage_" + r.target
		restored := "SELECT " + r.columns + " FROM " + r.source
		q := "SELECT NOT EXISTS((" + staged + " EXCEPT ALL " + restored + ") UNION ALL (" + restored + " EXCEPT ALL " + staged + "))"
		if err := tx.QueryRow(ctx, q).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return errors.New("rollback verification mismatch in " + r.target)
		}
	}
	var next, existing int64
	const nextSQL = "SELECT greatest(last_value+is_called::int,coalesce((SELECT max(logid)+1 FROM vm_logs),1)) FROM vm_logs_logid_seq"
	if err := snapshot.QueryRow(ctx, nextSQL).Scan(&next); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, nextSQL).Scan(&existing); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("ALTER SEQUENCE vm_logs_logid_seq RESTART WITH %d", max(next, existing))); err != nil {
		return err
	}
	if apply {
		return tx.Commit(ctx)
	}
	return tx.Rollback(ctx)
}
