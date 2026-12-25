package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"omny.dev/server/internal/model"
)

// An item ID identifies a single owner's history. Only a refresh by that
// owner can reuse it, even when another object has exactly the same key.
func (p *Postgres) UpsertDiscoveredItem(ctx context.Context, owner model.DiscoveredObject, it model.Item) (bool, error) {
	it.Params = map[string]any{"_lld_rule_id": owner.LLDRuleID, "_lld_discovery_key": owner.DiscoveryKey}
	var created bool
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		previous, err := lockDiscoveryOwners(ctx, tx, owner, it)
		if err != nil {
			return err
		}
		if previous == 0 {
			tag, err := tx.Exec(ctx, `UPDATE items SET name=$3,value_type=$4,delay=$5,units=$6,history=$7,trends=$8,updated_at=now()
 WHERE hostid=$1 AND key_=$2 AND params @> $9::jsonb`, it.HostID, it.Key, it.Name, it.ValueType, it.Delay, it.Units, it.History, it.Trends, it.Params)
			if err != nil || tag.RowsAffected() != 0 {
				return err
			}
		}
		oldID, err := prepareDiscoverySlot(ctx, tx, previous, it)
		if err != nil {
			return err
		}
		next, err := createItem(ctx, tx, it)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "items_hostid_key__key" {
				return ErrConflict
			}
			return err
		}
		created = true
		if oldID == 0 {
			return nil
		}
		// Manual rules follow the host/key. Preserve their function IDs and order.
		if _, err = tx.Exec(ctx, `UPDATE functions f SET itemid=$2 FROM triggers t
 WHERE f.itemid=$1 AND t.triggerid=f.triggerid AND t.discovery_objectid IS NULL`, oldID, next.ItemID); err != nil {
			return err
		}
		if err := moveSlotDependents(ctx, tx, oldID, next.ItemID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM items WHERE itemid=$1", oldID)
		return err
	})
	return created && err == nil, err
}

// Only accept the two markers written by discovery. User parameters may
// contain arbitrary JSON, including values that cannot be cast to bigint.
const discoveryRuleID = `CASE WHEN jsonb_typeof(i.params->'_lld_rule_id')='number'
 AND i.params->>'_lld_rule_id' ~ '^[1-9][0-9]*$'
 AND (i.params->'_lld_rule_id') <= '9223372036854775807'::jsonb
 AND jsonb_typeof(i.params->'_lld_discovery_key')='string'
 AND i.params->>'_lld_discovery_key' ~ '^[0-9a-f]{64}$'
 THEN (i.params->>'_lld_rule_id')::bigint END`

func lockDiscoveryOwners(ctx context.Context, tx pgx.Tx, owner model.DiscoveredObject, it model.Item) (uint64, error) {
	// Lock both owners in ID order before their triggers and the item.
	// Concurrent materialization and grace expiry use the same object rows.
	var previous uint64
	err := tx.QueryRow(ctx, `WITH locked AS MATERIALIZED (
 SELECT o.id,o.state,o.lld_ruleid,o.discovery_key FROM discovered_objects o
 WHERE o.id IN ($1,(SELECT prior.id FROM items i JOIN discovered_objects prior
 ON prior.lld_ruleid=`+discoveryRuleID+` AND prior.discovery_key=i.params->>'_lld_discovery_key'
 WHERE i.hostid=$2 AND i.key_=$3))
 ORDER BY o.id FOR UPDATE OF o)
 SELECT coalesce(max(id) FILTER (WHERE id<>$1),0) FROM locked
 HAVING bool_or(id=$1 AND state='active' AND lld_ruleid=$4 AND discovery_key=$5)`,
		owner.ID, it.HostID, it.Key, owner.LLDRuleID, owner.DiscoveryKey).Scan(&previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	return previous, err
}

func prepareDiscoverySlot(ctx context.Context, tx pgx.Tx, previous uint64, it model.Item) (uint64, error) {
	if previous != 0 {
		_, err := tx.Exec(ctx, `UPDATE triggers t SET discovery_suspended=true
 WHERE t.discovery_objectid=$1 AND EXISTS (SELECT FROM functions f JOIN items i USING(itemid)
 WHERE f.triggerid=t.triggerid AND i.hostid=$2 AND i.key_=$3)`, previous, it.HostID, it.Key)
		if err != nil {
			return 0, err
		}
	}
	// Recheck the item after locking owners and triggers. Deleting a rule
	// cascades to its objects but leaves the generated item and its metadata.
	var id uint64
	var transferable bool
	err := tx.QueryRow(ctx, `SELECT i.itemid,
 CASE WHEN $3::bigint<>0 THEN EXISTS (
   SELECT FROM discovered_objects o WHERE o.id=$3 AND o.lld_ruleid=src.rule_id
   AND i.params->>'_lld_discovery_key'=o.discovery_key)
 ELSE src.rule_id IS NOT NULL AND NOT EXISTS (SELECT FROM lld_rule r WHERE r.lld_ruleid=src.rule_id)
 END FROM items i CROSS JOIN LATERAL (SELECT `+discoveryRuleID+` AS rule_id) src WHERE hostid=$1 AND key_=$2 FOR UPDATE OF i`, it.HostID, it.Key, previous).Scan(&id, &transferable)
	if errors.Is(err, pgx.ErrNoRows) && previous == 0 {
		return 0, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	if err != nil {
		return 0, err
	}
	if !transferable {
		return 0, ErrConflict
	}
	_, err = tx.Exec(ctx, "UPDATE items SET hostid=NULL WHERE itemid=$1", id)
	return id, err
}

// Only direct children change parent. The existing dependent_rule_change
// trigger invalidates queued work and clears delta state for the old source.
func moveSlotDependents(ctx context.Context, tx pgx.Tx, oldID, newID uint64) error {
	_, err := tx.Exec(ctx, `WITH children AS MATERIALIZED (
 SELECT itemid, params ?| array['_lld_rule_id','_lld_discovery_key'] AS owned
 FROM items WHERE type=18 AND master_itemid=$1 ORDER BY itemid FOR UPDATE
 )
 UPDATE items i SET master_itemid=CASE WHEN c.owned THEN NULL ELSE $2::bigint END,
 status=CASE WHEN c.owned THEN 1 ELSE i.status END,
 params=CASE WHEN c.owned THEN i.params || jsonb_build_object('_lld_detached_master_id',$1::bigint) ELSE i.params END,
 updated_at=now() FROM children c WHERE i.itemid=c.itemid`, oldID, newID)
	return err
}
