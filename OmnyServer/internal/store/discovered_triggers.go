package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger/expression"
)

// UpsertDiscoveredTrigger keeps identity independent of the expanded text.
// The object ID already identifies a unique (rule, discovery key) pair.
func (p *Postgres) UpsertDiscoveredTrigger(ctx context.Context, objectID uint64, prototype model.TriggerPrototype, t model.Trigger) error {
	node, err := expression.Parse(t.Expression)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTriggerConfig, err)
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Refuse to apply stale expansion after a concurrent prototype edit.
		tag, err := tx.Exec(ctx, `SELECT 1 FROM discovered_objects o JOIN trigger_prototypes p USING(lld_ruleid)
 WHERE o.id=$1 AND p.prototypeid=$2 AND p.lld_ruleid=$3 AND o.state='active'
 AND (p.name,p.expression,p.priority)=($4,$5,$6) FOR SHARE OF o,p`,
			objectID, prototype.PrototypeID, prototype.LLDRuleID, prototype.Name, prototype.Expression, prototype.Priority)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrConflict
		}
		var id uint64
		err = tx.QueryRow(ctx, `INSERT INTO triggers AS t
 (discovery_objectid,discovery_prototypeid,description,expression,priority)
 VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(discovery_objectid,discovery_prototypeid) WHERE discovery_objectid IS NOT NULL
 DO UPDATE SET description=excluded.description,expression=excluded.expression,
 priority=excluded.priority,updated_at=now()
 WHERE (t.description,t.expression,t.priority) IS DISTINCT FROM
 (excluded.description,excluded.expression,excluded.priority)
 RETURNING triggerid`, objectID, prototype.PrototypeID, t.Description, t.Expression, t.Priority).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // Unchanged: preserve the pending deadline.
		}
		if err != nil {
			return err
		}
		_, _, err = bindTrigger(ctx, tx, id, expression.CollectFuncs(node))
		return err
	})
}
