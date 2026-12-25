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
 priority=excluded.priority,discovery_suspended=false,updated_at=now()
 WHERE t.discovery_suspended OR (t.description,t.expression,t.priority) IS DISTINCT FROM
 (excluded.description,excluded.expression,excluded.priority)
 RETURNING triggerid`, objectID, prototype.PrototypeID, t.Description, t.Expression, t.Priority).Scan(&id)
		unchanged := errors.Is(err, pgx.ErrNoRows)
		if unchanged {
			// ON CONFLICT locked the unchanged row. A separate statement sees
			// a concurrent insert even if it committed during the upsert.
			err = tx.QueryRow(ctx, `SELECT triggerid FROM triggers
 WHERE discovery_objectid=$1 AND discovery_prototypeid=$2`, objectID, prototype.PrototypeID).Scan(&id)
		}
		if err != nil {
			return err
		}
		links, err := bindTrigger(ctx, tx, id, expression.CollectFuncs(node))
		if err == nil && unchanged && links.changed {
			// Ingestion may have drained the first sample before the link existed.
			_, err = tx.Exec(ctx, `INSERT INTO trigger_schedule(triggerid,due_clock)
 SELECT triggerid,0 FROM triggers WHERE triggerid=$1 AND status=0 AND templateid IS NULL
 ON CONFLICT(triggerid) DO UPDATE SET due_clock=0,due_ns=0,failures=0,reason=''`, id)
		}
		return err
	})
}
