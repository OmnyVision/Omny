package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

const lldRuleColumns = `lld_ruleid, hostid, name, key_, type, delay, status, grace_period, created_at, updated_at`

func scanLLDRule(row pgx.Row) (model.LLDRule, error) {
	var r model.LLDRule
	err := row.Scan(&r.LLDRuleID, &r.HostID, &r.Name, &r.Key, &r.Type, &r.Delay, &r.Status, &r.GracePeriod, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (p *Postgres) ListLLDRules(ctx context.Context) ([]model.LLDRule, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+lldRuleColumns+` FROM lld_rule ORDER BY lld_ruleid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LLDRule
	for rows.Next() {
		r, err := scanLLDRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *Postgres) GetLLDRule(ctx context.Context, id uint64) (model.LLDRule, error) {
	r, err := scanLLDRule(p.pool.QueryRow(ctx, `SELECT `+lldRuleColumns+` FROM lld_rule WHERE lld_ruleid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.LLDRule{}, ErrNotFound
	}
	return r, err
}

func (p *Postgres) CreateLLDRule(ctx context.Context, r model.LLDRule) (model.LLDRule, error) {
	if r.GracePeriod <= 0 {
		r.GracePeriod = 1800
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO lld_rule (hostid, name, key_, type, delay, status, grace_period)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING lld_ruleid, created_at, updated_at`,
		r.HostID, r.Name, r.Key, r.Type, r.Delay, r.Status, r.GracePeriod).Scan(&r.LLDRuleID, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (p *Postgres) UpdateLLDRule(ctx context.Context, r model.LLDRule) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE lld_rule SET name = $1, key_ = $2, type = $3, delay = $4, status = $5, grace_period = $6, updated_at = now()
		WHERE lld_ruleid = $7`,
		r.Name, r.Key, r.Type, r.Delay, r.Status, r.GracePeriod, r.LLDRuleID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteLLDRule(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM lld_rule WHERE lld_ruleid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListItemPrototypes(ctx context.Context, ruleID uint64) ([]model.ItemPrototype, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT prototypeid, lld_ruleid, name, key_, type, value_type, delay, units, history, trends
		FROM item_prototypes WHERE lld_ruleid = $1 ORDER BY prototypeid`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ItemPrototype
	for rows.Next() {
		var it model.ItemPrototype
		if err := rows.Scan(&it.PrototypeID, &it.LLDRuleID, &it.Name, &it.Key, &it.Type, &it.ValueType, &it.Delay, &it.Units, &it.History, &it.Trends); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateItemPrototype(ctx context.Context, it model.ItemPrototype) (model.ItemPrototype, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO item_prototypes (lld_ruleid, name, key_, type, value_type, delay, units, history, trends)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING prototypeid`,
		it.LLDRuleID, it.Name, it.Key, it.Type, it.ValueType, it.Delay, it.Units, it.History, it.Trends).Scan(&it.PrototypeID)
	return it, err
}

func (p *Postgres) DeleteItemPrototype(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM item_prototypes WHERE prototypeid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListTriggerPrototypes(ctx context.Context, ruleID uint64) ([]model.TriggerPrototype, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT prototypeid, lld_ruleid, name, expression, priority
		FROM trigger_prototypes WHERE lld_ruleid = $1 ORDER BY prototypeid`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TriggerPrototype
	for rows.Next() {
		var t model.TriggerPrototype
		if err := rows.Scan(&t.PrototypeID, &t.LLDRuleID, &t.Name, &t.Expression, &t.Priority); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateTriggerPrototype(ctx context.Context, t model.TriggerPrototype) (model.TriggerPrototype, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO trigger_prototypes (lld_ruleid, name, expression, priority)
		VALUES ($1, $2, $3, $4) RETURNING prototypeid`,
		t.LLDRuleID, t.Name, t.Expression, t.Priority).Scan(&t.PrototypeID)
	return t, err
}

func (p *Postgres) DeleteTriggerPrototype(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM trigger_prototypes WHERE prototypeid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListLLDFilters(ctx context.Context, ruleID uint64) ([]model.LLDFilter, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT filterid, lld_ruleid, macro, operator, pattern
		FROM lld_filters WHERE lld_ruleid = $1 ORDER BY filterid`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LLDFilter
	for rows.Next() {
		var f model.LLDFilter
		if err := rows.Scan(&f.FilterID, &f.LLDRuleID, &f.Macro, &f.Operator, &f.Pattern); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateLLDFilter(ctx context.Context, f model.LLDFilter) (model.LLDFilter, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO lld_filters (lld_ruleid, macro, operator, pattern)
		VALUES ($1, $2, $3, $4) RETURNING filterid`,
		f.LLDRuleID, f.Macro, f.Operator, f.Pattern).Scan(&f.FilterID)
	return f, err
}

func (p *Postgres) DeleteLLDFilter(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM lld_filters WHERE filterid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListLLDOverrides(ctx context.Context, ruleID uint64) ([]model.LLDOverride, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT overrideid, lld_ruleid, condition, operation
		FROM lld_overrides WHERE lld_ruleid = $1 ORDER BY overrideid`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LLDOverride
	for rows.Next() {
		var o model.LLDOverride
		var cond, op []byte
		if err := rows.Scan(&o.OverrideID, &o.LLDRuleID, &cond, &op); err != nil {
			return nil, err
		}
		if o.Condition, err = unmarshalJSONB(cond); err != nil {
			return nil, err
		}
		if o.Operation, err = unmarshalJSONB(op); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateLLDOverride(ctx context.Context, o model.LLDOverride) (model.LLDOverride, error) {
	cond, err := marshalJSONB(o.Condition)
	if err != nil {
		return o, err
	}
	op, err := marshalJSONB(o.Operation)
	if err != nil {
		return o, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO lld_overrides (lld_ruleid, condition, operation)
		VALUES ($1, $2, $3) RETURNING overrideid`,
		o.LLDRuleID, cond, op).Scan(&o.OverrideID)
	return o, err
}

func (p *Postgres) DeleteLLDOverride(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM lld_overrides WHERE overrideid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListDiscoveredObjects(ctx context.Context, ruleID uint64) ([]model.DiscoveredObject, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id, lld_ruleid, discovery_key, macro_values, generation, first_seen, last_seen, state
		FROM discovered_objects WHERE lld_ruleid = $1 ORDER BY id`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DiscoveredObject
	for rows.Next() {
		var o model.DiscoveredObject
		var mv []byte
		if err := rows.Scan(&o.ID, &o.LLDRuleID, &o.DiscoveryKey, &mv, &o.Generation, &o.FirstSeen, &o.LastSeen, &o.State); err != nil {
			return nil, err
		}
		if o.MacroValues, err = unmarshalStringMap(mv); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertDiscoveredObject создаёт или обновляет объект по (rule, discovery_key).
func (p *Postgres) UpsertDiscoveredObject(ctx context.Context, o model.DiscoveredObject) (model.DiscoveredObject, error) {
	mv, err := marshalStringMap(o.MacroValues)
	if err != nil {
		return o, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO discovered_objects (lld_ruleid, discovery_key, macro_values, generation, state)
		VALUES ($1, $2, $3, $4, 'active')
		ON CONFLICT (lld_ruleid, discovery_key) DO UPDATE
			SET macro_values = EXCLUDED.macro_values, generation = discovered_objects.generation + 1, last_seen = now(), state = 'active'
		RETURNING id, generation, first_seen, last_seen, state`,
		o.LLDRuleID, o.DiscoveryKey, mv, o.Generation).Scan(&o.ID, &o.Generation, &o.FirstSeen, &o.LastSeen, &o.State)
	return o, err
}

// UpdateDiscoveredObjectState меняет состояние объекта (stale/removed).
func (p *Postgres) UpdateDiscoveredObjectState(ctx context.Context, object model.DiscoveredObject, state string) (bool, error) {
	// A concurrent discovery increments generation even when state stays active.
	var changed bool
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE discovered_objects SET state=$1
 WHERE id=$2 AND generation=$3 AND state=$4`, state, object.ID, object.Generation, object.State)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		changed = true
		if state == "removed" {
			// The owner and its triggers are locked before deleting owned items.
			_, err = tx.Exec(ctx, `DELETE FROM items i USING discovered_objects o, lld_rule r
 WHERE o.id=$1 AND r.lld_ruleid=o.lld_ruleid AND i.hostid=r.hostid
 AND i.params->>'_lld_rule_id'=o.lld_ruleid::text
 AND i.params->>'_lld_discovery_key'=o.discovery_key`, object.ID)
		}
		return err
	})
	return changed && err == nil, err
}

func (p *Postgres) CreateLLDRun(ctx context.Context, r model.LLDRun) (model.LLDRun, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO lld_runs (lld_ruleid, created, updated, stale, removed)
		VALUES ($1, $2, $3, $4, $5) RETURNING runid, started_at`,
		r.LLDRuleID, r.Created, r.Updated, r.Stale, r.Removed).Scan(&r.RunID, &r.StartedAt)
	return r, err
}

func (p *Postgres) ListLLDRuns(ctx context.Context, ruleID uint64) ([]model.LLDRun, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT runid, lld_ruleid, created, updated, stale, removed, started_at, finished_at
		FROM lld_runs WHERE lld_ruleid = $1 ORDER BY runid DESC LIMIT 100`, ruleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.LLDRun
	for rows.Next() {
		var r model.LLDRun
		if err := rows.Scan(&r.RunID, &r.LLDRuleID, &r.Created, &r.Updated, &r.Stale, &r.Removed, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
