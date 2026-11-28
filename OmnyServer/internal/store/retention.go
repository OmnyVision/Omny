package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

// --- Retention policies ---

const retentionPolicyColumns = `policyid, name, history_days, trends_days, compression_days, downsample_enabled, created_at, updated_at`

func scanRetentionPolicy(row pgx.Row) (model.RetentionPolicy, error) {
	var p model.RetentionPolicy
	err := row.Scan(&p.PolicyID, &p.Name, &p.HistoryDays, &p.TrendsDays, &p.CompressionDays, &p.DownsampleEnabled, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (p *Postgres) ListRetentionPolicies(ctx context.Context) ([]model.RetentionPolicy, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+retentionPolicyColumns+` FROM retention_policies ORDER BY policyid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RetentionPolicy
	for rows.Next() {
		pol, err := scanRetentionPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pol)
	}
	return out, rows.Err()
}

func (p *Postgres) GetRetentionPolicy(ctx context.Context, id uint64) (model.RetentionPolicy, error) {
	pol, err := scanRetentionPolicy(p.pool.QueryRow(ctx, `SELECT `+retentionPolicyColumns+` FROM retention_policies WHERE policyid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.RetentionPolicy{}, ErrNotFound
	}
	return pol, err
}

func (p *Postgres) CreateRetentionPolicy(ctx context.Context, pol model.RetentionPolicy) (model.RetentionPolicy, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO retention_policies (name, history_days, trends_days, compression_days, downsample_enabled)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING policyid, created_at, updated_at`,
		pol.Name, pol.HistoryDays, pol.TrendsDays, pol.CompressionDays, pol.DownsampleEnabled,
	).Scan(&pol.PolicyID, &pol.CreatedAt, &pol.UpdatedAt)
	return pol, err
}

func (p *Postgres) UpdateRetentionPolicy(ctx context.Context, pol model.RetentionPolicy) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE retention_policies SET name = $1, history_days = $2, trends_days = $3, compression_days = $4, downsample_enabled = $5, updated_at = now()
		WHERE policyid = $6`,
		pol.Name, pol.HistoryDays, pol.TrendsDays, pol.CompressionDays, pol.DownsampleEnabled, pol.PolicyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteRetentionPolicy(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM retention_policies WHERE policyid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Retention bindings ---

func (p *Postgres) ListRetentionBindings(ctx context.Context) ([]model.RetentionBinding, error) {
	rows, err := p.pool.Query(ctx, `SELECT bindingid, policyid, scope_type, scope_id, created_at FROM retention_bindings ORDER BY bindingid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RetentionBinding
	for rows.Next() {
		var b model.RetentionBinding
		if err := rows.Scan(&b.BindingID, &b.PolicyID, &b.ScopeType, &b.ScopeID, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SetRetentionBinding создаёт или обновляет привязку политики к scope.
func (p *Postgres) SetRetentionBinding(ctx context.Context, b model.RetentionBinding) (model.RetentionBinding, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO retention_bindings (policyid, scope_type, scope_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (scope_type, scope_id) DO UPDATE SET policyid = EXCLUDED.policyid
		RETURNING bindingid, created_at`,
		b.PolicyID, b.ScopeType, b.ScopeID).Scan(&b.BindingID, &b.CreatedAt)
	return b, err
}

func (p *Postgres) DeleteRetentionBinding(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM retention_bindings WHERE bindingid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListItemIDsByGroup возвращает itemid всех элементов хостов указанной группы.
func (p *Postgres) ListItemIDsByGroup(ctx context.Context, groupID uint64) ([]uint64, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT i.itemid
		FROM items i
		JOIN hosts_groups hg ON hg.hostid = i.hostid
		WHERE hg.groupid = $1
		ORDER BY i.itemid`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint64
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListItemGroupIDs возвращает группы каждого элемента (itemid → groupids).
// Элементы без групп присутствуют с пустым списком.
func (p *Postgres) ListItemGroupIDs(ctx context.Context) (map[uint64][]uint64, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT i.itemid, hg.groupid
		FROM items i
		LEFT JOIN hosts_groups hg ON hg.hostid = i.hostid
		ORDER BY i.itemid, hg.groupid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[uint64][]uint64)
	for rows.Next() {
		var itemID uint64
		var groupID *uint64
		if err := rows.Scan(&itemID, &groupID); err != nil {
			return nil, err
		}
		if _, ok := out[itemID]; !ok {
			out[itemID] = []uint64{}
		}
		if groupID != nil {
			out[itemID] = append(out[itemID], *groupID)
		}
	}
	return out, rows.Err()
}

// DownsamplingEnabled сообщает, включён ли downsampling хотя бы в одной политике.
func (p *Postgres) DownsamplingEnabled(ctx context.Context) (bool, error) {
	var enabled bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM retention_policies WHERE downsample_enabled = true)`).Scan(&enabled)
	return enabled, err
}

// DeleteHistoryOlderThan удаляет историю и тренды для указанных элементов старше cutoff.
func (p *Postgres) DeleteHistoryOlderThan(ctx context.Context, itemIDs []uint64, historyCutoff, trendsCutoff int64) error {
	if len(itemIDs) == 0 {
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO trend_cleanup SELECT id,$2,$3 FROM unnest($1::bigint[]) AS id ORDER BY id
 ON CONFLICT(itemid) DO UPDATE SET history_cutoff=greatest(trend_cleanup.history_cutoff,excluded.history_cutoff),
 trends_cutoff=greatest(trend_cleanup.trends_cutoff,excluded.trends_cutoff)`, itemIDs, historyCutoff, trendsCutoff); err != nil {
		return err
	}
	for _, table := range []string{"history", "history_uint", "history_str", "history_text", "history_log"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE itemid = ANY($1) AND clock < $2`, itemIDs, historyCutoff); err != nil {
			return err
		}
	}
	for _, table := range []string{"trends", "trends_uint", "trends_daily", "trends_daily_uint", "trends_weekly", "trends_weekly_uint"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE itemid = ANY($1) AND clock < $2`, itemIDs, trendsCutoff); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
