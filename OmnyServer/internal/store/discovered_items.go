package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// An item ID identifies a single owner's history. Only a refresh by that
// owner can reuse it, even when another object has exactly the same key.
func (p *Postgres) UpsertDiscoveredItem(ctx context.Context, owner model.DiscoveredObject, it model.Item) (bool, error) {
	it.Params = map[string]any{"_lld_rule_id": owner.LLDRuleID, "_lld_discovery_key": owner.DiscoveryKey}
	var created bool
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Lock both owners in ID order before their triggers and the item.
		// Concurrent materialization and grace expiry use the same object rows.
		var previous uint64
		err := tx.QueryRow(ctx, `WITH locked AS MATERIALIZED (
 SELECT o.id,o.state,o.lld_ruleid,o.discovery_key FROM discovered_objects o
 WHERE o.id IN ($1,(SELECT prior.id FROM items i JOIN discovered_objects prior
 ON prior.lld_ruleid=(i.params->>'_lld_rule_id')::bigint AND prior.discovery_key=i.params->>'_lld_discovery_key'
 WHERE i.hostid=$2 AND i.key_=$3))
 ORDER BY o.id FOR UPDATE OF o)
 SELECT coalesce(max(id) FILTER (WHERE id<>$1),0) FROM locked
 HAVING bool_or(id=$1 AND state='active' AND lld_ruleid=$4 AND discovery_key=$5)`,
			owner.ID, it.HostID, it.Key, owner.LLDRuleID, owner.DiscoveryKey).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		var oldID uint64
		if previous != 0 {
			oldID, err = detachDiscoveredItem(ctx, tx, previous, it)
			if err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE items SET name=$3,value_type=$4,delay=$5,units=$6,history=$7,trends=$8,updated_at=now()
 WHERE hostid=$1 AND key_=$2 AND params @> $9::jsonb`, it.HostID, it.Key, it.Name, it.ValueType, it.Delay, it.Units, it.History, it.Trends, it.Params)
			if err != nil || tag.RowsAffected() != 0 {
				return err
			}
		}
		next, err := createItem(ctx, tx, it)
		if err != nil {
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
		_, err = tx.Exec(ctx, "DELETE FROM items WHERE itemid=$1", oldID)
		return err
	})
	return created && err == nil, err
}

func detachDiscoveredItem(ctx context.Context, tx pgx.Tx, previous uint64, it model.Item) (uint64, error) {
	_, err := tx.Exec(ctx, `UPDATE triggers t SET discovery_suspended=true
 WHERE t.discovery_objectid=$1 AND EXISTS (SELECT FROM functions f JOIN items i USING(itemid)
 WHERE f.triggerid=t.triggerid AND i.hostid=$2 AND i.key_=$3)`, previous, it.HostID, it.Key)
	if err != nil {
		return 0, err
	}
	// Release the unique host/key inside the transaction. This waits for
	// accepted writers, wakes remaining rules and keeps their links until moved.
	var id uint64
	err = tx.QueryRow(ctx, `UPDATE items i SET hostid=NULL FROM discovered_objects o
 WHERE o.id=$1 AND i.hostid=$2 AND i.key_=$3 AND i.params->>'_lld_rule_id'=o.lld_ruleid::text
 AND i.params->>'_lld_discovery_key'=o.discovery_key RETURNING i.itemid`, previous, it.HostID, it.Key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrConflict
	}
	return id, err
}
