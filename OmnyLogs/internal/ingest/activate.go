package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/pkg/protocol"
	"omny.dev/proto/access"
)

var errHistoricalID = errors.New("historical extended log ID")

func auditPair(ctx context.Context, server, logs *pgxpool.Pool) (*proof, error) {
	return inspectPair(ctx, server, logs, false)
}

// Activate runs only in the privileged installer. Hold both sets of locks
// through the local permit commit. Runtime credentials cannot modify it.
func Activate(ctx context.Context, server, logs *pgxpool.Pool) error {
	_, err := inspectPair(ctx, server, logs, true)
	return err
}

// PostgreSQL pg_trigger.tgtype bits. Absence of ROW means FOR EACH STATEMENT.
const (
	triggerRow      = 1
	triggerBefore   = 2
	triggerDelete   = 8
	triggerUpdate   = 16
	triggerTruncate = 32
)

func verifyOwnershipFence(ctx context.Context, tx pgx.Tx, p *proof) error {
	// Migration 37 deliberately uses NOT VALID for history. PostgreSQL still
	// enforces new writes. inspectPair audits the old rows under table locks.
	// Reject unknown PostgreSQL 16 expressions rather than guessing equivalence.
	const bounds = "((octet_length(sample_id) >= 1) AND (octet_length(sample_id) <= 128))"
	return tx.QueryRow(ctx, `SELECT replace(installation_id::text,'-',''),replace(ownership_generation::text,'-','')
 FROM logs_route WHERE installation_id::text=$1 AND
 EXISTS(SELECT FROM schema_migrations WHERE version='00037_log_id_ownership') AND
 EXISTS(SELECT FROM pg_constraint WHERE conrelid='sample_owners'::regclass AND conname='owner_legacy_id' AND contype='c' AND pg_get_expr(conbin,conrelid)=$2) AND
 EXISTS(SELECT FROM pg_constraint WHERE conrelid='ingest_receipts'::regclass AND conname='receipt_legacy_id' AND contype='c' AND pg_get_expr(conbin,conrelid)=$2) AND
 EXISTS(SELECT FROM pg_trigger WHERE tgrelid='sample_owners'::regclass AND tgname='owner_permanent' AND tgfoid='immutable_sample_owner()'::regprocedure AND tgtype=$3 AND tgenabled IN ('O','A')) AND
 EXISTS(SELECT FROM pg_trigger WHERE tgrelid='ingest_receipts'::regclass AND tgname='receipt_identity' AND tgfoid='immutable_sample_owner()'::regprocedure AND tgtype=$4 AND tgenabled IN ('O','A'))`,
		p.Scope.Origin, bounds, triggerBefore|triggerUpdate|triggerDelete|triggerTruncate, triggerBefore|triggerUpdate|triggerRow).Scan(&p.Namespace.Installation, &p.Namespace.Generation)
}

func inspectPair(ctx context.Context, server, logs *pgxpool.Pool, install bool) (*proof, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	a, err := server.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer a.Rollback(context.Background())
	b, err := logs.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Rollback(context.Background())
	if _, err = a.Exec(ctx, "LOCK TABLE logs_route,logs_access_authority,sample_owners,ingest_receipts,ingest_jobs,history,history_uint,history_str,history_text,history_log IN SHARE MODE"); err != nil {
		return nil, err
	}
	if _, err = b.Exec(ctx, "SET LOCAL synchronous_commit=on"); err != nil {
		return nil, err
	}
	if _, err = b.Exec(ctx, "LOCK TABLE logs_transfer_gate,logs_transfer_runs,logs_access,log_receipts,vm_logs IN SHARE MODE"); err != nil {
		return nil, err
	}
	if _, err = b.Exec(ctx, "LOCK TABLE logs_permit IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return nil, err
	}
	var p proof
	if err = b.QueryRow(ctx, "SELECT origin,epoch,transfer_epoch FROM log_claim_scope").Scan(&p.Scope.Origin, &p.Scope.Authority, &p.Scope.Transfer); err != nil {
		return nil, err
	}
	if err = verifyOwnershipFence(ctx, a, &p); err != nil {
		return nil, fmt.Errorf("unverified fence: %w", err)
	}
	var repeat bool
	var policy []byte
	if install {
		if err := checkSnapshotCapacity(ctx, a, b); err != nil {
			return nil, fmt.Errorf("activation requires a complete current snapshot: %w", err)
		}
		if err = a.QueryRow(ctx, `SELECT policy_hash FROM logs_access_authority WHERE singleton AND epoch=$1`, p.Scope.Authority).Scan(&policy); err != nil {
			return nil, err
		}
		if err = b.QueryRow(ctx, `SELECT EXISTS(SELECT FROM logs_permit WHERE origin=$1 AND namespace=$2::uuid)
  FROM logs_access WHERE singleton AND policy=$3 AND generation>invalid_through AND barrier=content
  AND expires_ms>extract(epoch FROM clock_timestamp())*1000+$4::bigint AND (SELECT max(version) FROM logs_schema_version)=7`,
			p.Scope.Origin, p.Namespace.Generation, policy, access.Skew.Milliseconds()).Scan(&repeat); err != nil {
			return nil, err
		}
	}
	var bad bool
	if err = a.QueryRow(ctx, "SELECT EXISTS(SELECT FROM sample_owners WHERE octet_length(sample_id) NOT BETWEEN 1 AND 128)").Scan(&bad); err != nil || bad {
		return nil, fmt.Errorf("owner collision: %v", err)
	}
	for _, table := range []string{"ingest_receipts", "ingest_jobs", "history", "history_uint", "history_str", "history_text", "history_log"} {
		if err = a.QueryRow(ctx, "SELECT EXISTS(SELECT FROM "+table+" LEFT JOIN sample_owners USING(sample_id) WHERE sample_id IS NOT NULL AND kind IS DISTINCT FROM 'metric')").Scan(&bad); err != nil || bad {
			return nil, fmt.Errorf("inconsistent %s: %v", table, err)
		}
	}
	if err = b.QueryRow(ctx, "SELECT EXISTS(SELECT FROM vm_logs v WHERE sample_id IS NOT NULL AND NOT EXISTS(SELECT FROM log_receipts r WHERE r.sample_id=v.sample_id))").Scan(&bad); err != nil || bad {
		return nil, fmt.Errorf("orphan log: %v", err)
	}
	rs, err := b.Query(ctx, "SELECT sample_id FROM log_receipts")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	check := func(ids []string) error {
		var n int
		if err := a.QueryRow(ctx, "SELECT count(*) FROM sample_owners WHERE kind='vm_log' AND sample_id=ANY($1)", ids).Scan(&n); err != nil || n != len(ids) {
			return fmt.Errorf("log owner mismatch: %v", err)
		}
		return nil
	}
	var ids []string
	for rs.Next() {
		var id string
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		if len(id) > 128 {
			ns, ok := protocol.ParseLogID(id)
			if !repeat || !ok || ns != p.Namespace {
				return nil, errHistoricalID
			}
			continue
		}
		ids = append(ids, id)
		if len(ids) == 1000 {
			if err := check(ids); err != nil {
				return nil, err
			}
			ids = ids[:0]
		}
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	if err := check(ids); err != nil {
		return nil, err
	}
	if install {
		tag, err := b.Exec(ctx, `INSERT INTO logs_permit(origin,epoch,transfer_epoch,namespace,policy,installed_run)
  SELECT $1,$2,$3,$4::uuid,$5,installed_run FROM logs_transfer_gate WHERE singleton AND NOT paused
  ON CONFLICT(singleton) DO UPDATE SET epoch=excluded.epoch,transfer_epoch=excluded.transfer_epoch,
  policy=excluded.policy,installed_run=excluded.installed_run,activation=gen_random_uuid()
  WHERE logs_permit.origin=excluded.origin AND logs_permit.namespace=excluded.namespace`,
			p.Scope.Origin, p.Scope.Authority, p.Scope.Transfer, p.Namespace.Generation, policy)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() != 1 {
			return nil, errors.New("installation changed")
		}
		if err = b.Commit(ctx); err != nil {
			return nil, err
		}
	}
	return &p, nil
}
