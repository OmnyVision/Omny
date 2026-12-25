package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger/expression"
)

var ErrTriggerConfig = errors.New("invalid trigger configuration")

func (p *Postgres) saveTrigger(ctx context.Context, t model.Trigger, create bool) (model.Trigger, error) {
	node, err := expression.Parse(t.Expression)
	if err != nil {
		return t, fmt.Errorf("%w: %v", ErrTriggerConfig, err)
	}
	tags, err := marshalTags(t.Tags)
	if err != nil {
		return t, err
	}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		args := []any{t.Description, t.Expression, t.Priority, t.Status, t.URL, t.TemplateID, tags}
		if create {
			err := tx.QueryRow(ctx, `INSERT INTO triggers(description,expression,priority,status,url,templateid,tags)
 VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING triggerid,created_at,updated_at`, args...).Scan(&t.TriggerID, &t.CreatedAt, &t.UpdatedAt)
			if err != nil {
				return err
			}
		} else {
			var suspended bool
			err := tx.QueryRow(ctx, `UPDATE triggers SET description=$1,expression=$2,priority=$3,status=$4,url=$5,templateid=$6,tags=$7,updated_at=now() WHERE triggerid=$8 RETURNING discovery_suspended`, append(args, t.TriggerID)...).Scan(&suspended)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil || suspended {
				return err
			}
		}
		if t.TemplateID != nil {
			_, err := tx.Exec(ctx, "DELETE FROM functions WHERE triggerid=$1", t.TriggerID)
			return err
		}
		_, err := bindTrigger(ctx, tx, t.TriggerID, expression.CollectFuncs(node))
		return err
	})
	return t, err
}

type triggerBindings struct {
	items   []int64
	enabled bool
	changed bool
}

// Resolve all keys from the current database, locking in the same order as
// ingest. A subsequent statement sees every writer that finished before us.
func bindTrigger(ctx context.Context, tx pgx.Tx, id uint64, refs []expression.FuncNode) (triggerBindings, error) {
	hosts, keys, names := make([]string, len(refs)), make([]string, len(refs)), make([]string, len(refs))
	for i, r := range refs {
		hosts[i], keys[i], names[i] = r.Host, r.ItemKey, r.Function
	}
	rows, err := tx.Query(ctx, `SELECT u.pos,i.itemid,h.status=0 AND i.status=0 FROM
 unnest($1::text[],$2::text[]) WITH ORDINALITY AS u(host,key,pos)
 JOIN hosts h ON h.name=u.host JOIN items i ON i.hostid=h.hostid AND i.key_=u.key
 WHERE NOT (i.params ? '_lld_discovery_key') OR NOT EXISTS (
 SELECT FROM triggers t JOIN discovered_objects o ON o.id=t.discovery_objectid
 WHERE t.triggerid=$3 AND (o.lld_ruleid::text,o.discovery_key) IS DISTINCT FROM
 (i.params->>'_lld_rule_id',i.params->>'_lld_discovery_key'))
 ORDER BY i.itemid FOR NO KEY UPDATE OF i FOR SHARE OF h`, hosts, keys, id)
	if err != nil {
		return triggerBindings{}, err
	}
	defer rows.Close()
	ids := make([]int64, len(refs))
	active := true
	for rows.Next() {
		var pos int
		var enabled bool
		var item int64
		if err := rows.Scan(&pos, &item, &enabled); err != nil {
			return triggerBindings{}, err
		}
		ids[pos-1] = item
		active = active && enabled
	}
	if err := rows.Err(); err != nil {
		return triggerBindings{}, err
	}
	for _, item := range ids {
		if item == 0 {
			return triggerBindings{}, fmt.Errorf("%w: item not found", ErrTriggerConfig)
		}
	}
	// Retain functionid for surviving links: it determines the primary host.
	batch := &pgx.Batch{}
	batch.Queue(`DELETE FROM functions f WHERE triggerid=$1 AND NOT EXISTS
 (SELECT FROM unnest($2::bigint[]) i WHERE i=f.itemid)`, id, ids)
	batch.Queue(`INSERT INTO functions(triggerid,itemid,name)
 SELECT $1,d.itemid,d.name FROM (
 SELECT DISTINCT ON (itemid) itemid,name,pos FROM unnest($2::bigint[],$3::text[])
 WITH ORDINALITY u(itemid,name,pos) ORDER BY itemid,pos) d
 WHERE NOT EXISTS (SELECT FROM functions f WHERE f.triggerid=$1 AND f.itemid=d.itemid)
 ORDER BY d.pos`, id, ids, names)
	results := tx.SendBatch(ctx, batch)
	removed, err := results.Exec()
	if err != nil {
		return triggerBindings{}, errors.Join(err, results.Close())
	}
	added, err := results.Exec()
	return triggerBindings{
		items:   ids,
		enabled: active,
		changed: removed.RowsAffected()+added.RowsAffected() > 0,
	}, errors.Join(err, results.Close())
}
