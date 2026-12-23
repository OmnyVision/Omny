package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"omny.dev/server/internal/model"
)

func marshalJSONB(v any) ([]byte, error) {
	if v == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(v)
}

func unmarshalJSONB(b []byte) (map[string]any, error) {
	if len(b) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func marshalStringSlice(s []string) ([]byte, error) {
	if s == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(s)
}

func unmarshalStringSlice(b []byte) ([]string, error) {
	if len(b) == 0 {
		return []string{}, nil
	}
	var s []string
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return s, nil
}

func marshalStringMap(m map[string]string) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func unmarshalStringMap(b []byte) (map[string]string, error) {
	if len(b) == 0 {
		return map[string]string{}, nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

const mediaTypeColumns = `mediatypeid, name, type, config, status, created_by, created_at, updated_at`

func scanMediaType(row pgx.Row) (model.MediaType, error) {
	var m model.MediaType
	var cfg []byte
	err := row.Scan(&m.MediaTypeID, &m.Name, &m.Type, &cfg, &m.Status, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	m.Config, err = unmarshalJSONB(cfg)
	return m, err
}

func (p *Postgres) ListMediaTypes(ctx context.Context) ([]model.MediaType, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+mediaTypeColumns+` FROM media_types ORDER BY mediatypeid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MediaType
	for rows.Next() {
		m, err := scanMediaType(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *Postgres) GetMediaType(ctx context.Context, id uint64) (model.MediaType, error) {
	m, err := scanMediaType(p.pool.QueryRow(ctx, `SELECT `+mediaTypeColumns+` FROM media_types WHERE mediatypeid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.MediaType{}, ErrNotFound
	}
	return m, err
}

func (p *Postgres) CreateMediaType(ctx context.Context, m model.MediaType) (model.MediaType, error) {
	cfg, err := marshalJSONB(m.Config)
	if err != nil {
		return m, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO media_types (name, type, config, status, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING mediatypeid, created_at, updated_at`,
		m.Name, m.Type, cfg, m.Status, m.CreatedBy).Scan(&m.MediaTypeID, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (p *Postgres) UpdateMediaType(ctx context.Context, m model.MediaType) error {
	cfg, err := marshalJSONB(m.Config)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE media_types SET name = $1, type = $2, config = $3, status = $4, updated_at = now()
		WHERE mediatypeid = $5`,
		m.Name, m.Type, cfg, m.Status, m.MediaTypeID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteMediaType(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM media_types WHERE mediatypeid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const actionColumns = `actionid, name, status, esc_period, escalation_id, created_by, created_at, updated_at`

func scanAction(row pgx.Row) (model.Action, error) {
	var a model.Action
	err := row.Scan(&a.ActionID, &a.Name, &a.Status, &a.EscPeriod, &a.EscalationID, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func (p *Postgres) ListActions(ctx context.Context) ([]model.Action, error) {
	return (AlertQueries{p.pool}).ListActions(ctx)
}

func (p AlertQueries) ListActions(ctx context.Context) ([]model.Action, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+actionColumns+` FROM actions ORDER BY actionid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Action
	for rows.Next() {
		a, err := scanAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) GetAction(ctx context.Context, id uint64) (model.Action, error) {
	a, err := scanAction(p.pool.QueryRow(ctx, `SELECT `+actionColumns+` FROM actions WHERE actionid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Action{}, ErrNotFound
	}
	return a, err
}

func (p *Postgres) CreateAction(ctx context.Context, a model.Action) (model.Action, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO actions (name, status, esc_period, escalation_id, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING actionid, created_at, updated_at`,
		a.Name, a.Status, a.EscPeriod, a.EscalationID, a.CreatedBy).Scan(&a.ActionID, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func (p *Postgres) UpdateAction(ctx context.Context, a model.Action) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE actions SET name = $1, status = $2, esc_period = $3, escalation_id = $4, updated_at = now()
		WHERE actionid = $5`,
		a.Name, a.Status, a.EscPeriod, a.EscalationID, a.ActionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteAction(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM actions WHERE actionid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListActionConditions(ctx context.Context, actionID uint64) ([]model.ActionCondition, error) {
	return (AlertQueries{p.pool}).ListActionConditions(ctx, actionID)
}

func (p AlertQueries) ListActionConditions(ctx context.Context, actionID uint64) ([]model.ActionCondition, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT conditionid, actionid, conditiontype, operator, value
		FROM action_conditions WHERE actionid = $1 ORDER BY conditionid`, actionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ActionCondition
	for rows.Next() {
		var c model.ActionCondition
		if err := rows.Scan(&c.ConditionID, &c.ActionID, &c.ConditionType, &c.Operator, &c.Value); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) ListActionOperations(ctx context.Context, actionID uint64) ([]model.ActionOperation, error) {
	return (AlertQueries{p.pool}).ListActionOperations(ctx, actionID)
}

func (p AlertQueries) ListActionOperations(ctx context.Context, actionID uint64) ([]model.ActionOperation, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT operationid, actionid, operationtype, op_type, mediatypeid, userid, send_to, subject, message, close_problem, ack_problem, set_severity
		FROM action_operations WHERE actionid = $1 ORDER BY operationid`, actionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ActionOperation
	for rows.Next() {
		var o model.ActionOperation
		var sendTo []byte
		if err := rows.Scan(&o.OperationID, &o.ActionID, &o.OperationType, &o.OpType, &o.MediaTypeID, &o.UserID, &sendTo, &o.Subject, &o.Message, &o.CloseProblem, &o.AckProblem, &o.SetSeverity); err != nil {
			return nil, err
		}
		if o.SendTo, err = unmarshalStringSlice(sendTo); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (p *Postgres) AddActionCondition(ctx context.Context, c model.ActionCondition) (model.ActionCondition, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO action_conditions (actionid, conditiontype, operator, value)
		VALUES ($1, $2, $3, $4) RETURNING conditionid`,
		c.ActionID, c.ConditionType, c.Operator, c.Value).Scan(&c.ConditionID)
	return c, err
}

func (p *Postgres) AddActionOperation(ctx context.Context, o model.ActionOperation) (model.ActionOperation, error) {
	sendTo, err := marshalStringSlice(o.SendTo)
	if err != nil {
		return o, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO action_operations (actionid, operationtype, op_type, mediatypeid, userid, send_to, subject, message, close_problem, ack_problem, set_severity)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING operationid`,
		o.ActionID, o.OperationType, o.OpType, o.MediaTypeID, o.UserID, sendTo, o.Subject, o.Message, o.CloseProblem, o.AckProblem, o.SetSeverity).Scan(&o.OperationID)
	return o, err
}

const alertColumns = `alertid, eventid, actionid, mediatypeid, userid, escalation_id, status, retries, next_attempt_at, last_error, sent_at, dedupe_key, idempotency_key, subject, message, created_at`

func scanAlert(row pgx.Row) (model.Alert, error) {
	var a model.Alert
	err := row.Scan(&a.AlertID, &a.EventID, &a.ActionID, &a.MediaTypeID, &a.UserID, &a.EscalationID, &a.Status, &a.Retries, &a.NextAttemptAt, &a.LastError, &a.SentAt, &a.DedupeKey, &a.IdempotencyKey, &a.Subject, &a.Message, &a.CreatedAt)
	return a, err
}

// AlertExistsByDedupeKey проверяет, существует ли уже уведомление с данным dedupe key.
func (p *Postgres) AlertExistsByDedupeKey(ctx context.Context, dedupeKey string) (bool, error) {
	if dedupeKey == "" {
		return false, nil
	}
	var exists bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM alerts WHERE dedupe_key = $1)`, dedupeKey).Scan(&exists)
	return exists, err
}

func (p *Postgres) CreateAlert(ctx context.Context, a model.Alert) (model.Alert, error) {
	return (AlertQueries{p.pool}).CreateAlert(ctx, a)
}

func (p AlertQueries) CreateAlert(ctx context.Context, a model.Alert) (model.Alert, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO alerts (eventid, actionid, mediatypeid, userid, escalation_id, status, retries, next_attempt_at, last_error, sent_at, dedupe_key, idempotency_key, subject, message)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (dedupe_key) WHERE dedupe_key != '' DO NOTHING
		RETURNING alertid, created_at`,
		a.EventID, a.ActionID, a.MediaTypeID, a.UserID, a.EscalationID, a.Status, a.Retries, a.NextAttemptAt, a.LastError, a.SentAt, a.DedupeKey, a.IdempotencyKey, a.Subject, a.Message,
	).Scan(&a.AlertID, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrConflict
	}
	return a, err
}

func (p *Postgres) ListAlerts(ctx context.Context) ([]model.Alert, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+alertColumns+` FROM alerts ORDER BY alertid DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) GetAlert(ctx context.Context, id uint64) (model.Alert, error) {
	a, err := scanAlert(p.pool.QueryRow(ctx, `SELECT `+alertColumns+` FROM alerts WHERE alertid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Alert{}, ErrNotFound
	}
	return a, err
}

func (p *Postgres) UpdateAlert(ctx context.Context, a model.Alert) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE alerts SET status = $1, retries = $2, next_attempt_at = $3, last_error = $4, sent_at = $5
		WHERE alertid = $6`,
		a.Status, a.Retries, a.NextAttemptAt, a.LastError, a.SentAt, a.AlertID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListPendingAlerts возвращает уведомления, готовые к доставке, и «забирает» их
// (FOR UPDATE SKIP LOCKED + отодвигает next_attempt_at), чтобы несколько worker'ов
// не доставляли одно уведомление дважды.
func (p *Postgres) ListPendingAlerts(ctx context.Context, limit int) ([]model.Alert, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT `+alertColumns+` FROM alerts
		WHERE status = 0 AND next_attempt_at <= $1
		ORDER BY next_attempt_at LIMIT $2
		FOR UPDATE SKIP LOCKED`, time.Now().Unix(), limit)
	if err != nil {
		return nil, err
	}

	var out []model.Alert
	var ids []uint64
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, a)
		ids = append(ids, a.AlertID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Забираем уведомления: отодвигаем next_attempt_at, чтобы другой worker не взял их.
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE alerts SET next_attempt_at = $1 WHERE alertid = ANY($2)`,
			time.Now().Add(60*time.Second).Unix(), ids); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *Postgres) CreateAlertDelivery(ctx context.Context, d model.AlertDelivery) (model.AlertDelivery, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO alert_deliveries (alertid, attempt, status, error, sent_at, escalation_step)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING deliveryid, created_at`,
		d.AlertID, d.Attempt, d.Status, d.Error, d.SentAt, d.EscalationStep).Scan(&d.DeliveryID, &d.CreatedAt)
	return d, err
}

func (p *Postgres) ListAlertDeliveries(ctx context.Context, alertID uint64) ([]model.AlertDelivery, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT deliveryid, alertid, attempt, status, error, sent_at, COALESCE(escalation_step, 0), created_at
		FROM alert_deliveries WHERE alertid = $1 ORDER BY deliveryid`, alertID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.AlertDelivery
	for rows.Next() {
		var d model.AlertDelivery
		if err := rows.Scan(&d.DeliveryID, &d.AlertID, &d.Attempt, &d.Status, &d.Error, &d.SentAt, &d.EscalationStep, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *Postgres) ListTimePeriods(ctx context.Context) ([]model.TimePeriod, error) {
	rows, err := p.pool.Query(ctx, `SELECT timeperiodid, name, config, created_at, updated_at FROM timeperiods ORDER BY timeperiodid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TimePeriod
	for rows.Next() {
		var t model.TimePeriod
		var cfg []byte
		if err := rows.Scan(&t.TimePeriodID, &t.Name, &cfg, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.Config, err = unmarshalJSONB(cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateTimePeriod(ctx context.Context, t model.TimePeriod) (model.TimePeriod, error) {
	cfg, err := marshalJSONB(t.Config)
	if err != nil {
		return t, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO timeperiods (name, config) VALUES ($1, $2)
		RETURNING timeperiodid, created_at, updated_at`,
		t.Name, cfg).Scan(&t.TimePeriodID, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (p *Postgres) GetTimePeriod(ctx context.Context, id uint64) (model.TimePeriod, error) {
	return (AlertQueries{p.pool}).GetTimePeriod(ctx, id)
}

func (p AlertQueries) GetTimePeriod(ctx context.Context, id uint64) (model.TimePeriod, error) {
	var t model.TimePeriod
	var cfg []byte
	err := p.pool.QueryRow(ctx, `SELECT timeperiodid, name, config, created_at, updated_at FROM timeperiods WHERE timeperiodid = $1`, id).
		Scan(&t.TimePeriodID, &t.Name, &cfg, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.TimePeriod{}, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.Config, err = unmarshalJSONB(cfg)
	return t, err
}

func (p *Postgres) UpdateTimePeriod(ctx context.Context, t model.TimePeriod) error {
	cfg, err := marshalJSONB(t.Config)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE timeperiods SET name = $1, config = $2, updated_at = now()
		WHERE timeperiodid = $3`, t.Name, cfg, t.TimePeriodID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteTimePeriod(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM timeperiods WHERE timeperiodid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const maintenanceColumns = `maintenanceid, name, active_since, active_till, timeperiodid, status, created_by, created_at, updated_at`

func scanMaintenance(row pgx.Row) (model.MaintenanceWindow, error) {
	var m model.MaintenanceWindow
	err := row.Scan(&m.MaintenanceID, &m.Name, &m.ActiveSince, &m.ActiveTill, &m.TimePeriodID, &m.Status, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (p *Postgres) ListMaintenanceWindows(ctx context.Context) ([]model.MaintenanceWindow, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+maintenanceColumns+` FROM maintenance_windows ORDER BY maintenanceid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MaintenanceWindow
	for rows.Next() {
		m, err := scanMaintenance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateMaintenanceWindow(ctx context.Context, m model.MaintenanceWindow) (model.MaintenanceWindow, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO maintenance_windows (name, active_since, active_till, timeperiodid, status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING maintenanceid, created_at, updated_at`,
		m.Name, m.ActiveSince, m.ActiveTill, m.TimePeriodID, m.Status, m.CreatedBy).Scan(&m.MaintenanceID, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (p *Postgres) UpdateMaintenanceWindow(ctx context.Context, m model.MaintenanceWindow) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE maintenance_windows SET name = $1, active_since = $2, active_till = $3, timeperiodid = $4, status = $5, updated_at = now()
		WHERE maintenanceid = $6`,
		m.Name, m.ActiveSince, m.ActiveTill, m.TimePeriodID, m.Status, m.MaintenanceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteMaintenanceWindow(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM maintenance_windows WHERE maintenanceid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListActiveMaintenanceWindows возвращает активные окна обслуживания.
func (p *Postgres) ListActiveMaintenanceWindows(ctx context.Context) ([]model.MaintenanceWindow, error) {
	return (AlertQueries{p.pool}).ListActiveMaintenanceWindows(ctx, time.Now().Unix())
}

func (p AlertQueries) ListActiveMaintenanceWindows(ctx context.Context, clock int64) ([]model.MaintenanceWindow, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+maintenanceColumns+` FROM maintenance_windows
		WHERE status = 0 AND active_since <= $1 AND (active_till = 0 OR active_till >= $1)
		ORDER BY maintenanceid`, clock)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.MaintenanceWindow
	for rows.Next() {
		m, err := scanMaintenance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

const suppressionColumns = `suppressionid, name, conditions, item_id, host_id, trigger_id, tag_key, tag_value, active_until, status, created_by, created_at, updated_at`

func scanSuppression(row pgx.Row) (model.EventSuppression, error) {
	var s model.EventSuppression
	var cond []byte
	err := row.Scan(&s.SuppressionID, &s.Name, &cond, &s.ItemID, &s.HostID, &s.TriggerID, &s.TagKey, &s.TagValue, &s.ActiveUntil, &s.Status, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	s.Conditions, err = unmarshalJSONB(cond)
	return s, err
}

func (p *Postgres) ListEventSuppressions(ctx context.Context) ([]model.EventSuppression, error) {
	return (AlertQueries{p.pool}).listSuppressions(ctx, nil)
}

func (p AlertQueries) OpeningSuppressions(ctx context.Context, clock int64) ([]model.EventSuppression, error) {
	return p.listSuppressions(ctx, &clock)
}

func (p AlertQueries) listSuppressions(ctx context.Context, clock *int64) ([]model.EventSuppression, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+suppressionColumns+` FROM event_suppressions
 WHERE $1::bigint IS NULL OR (status=0 AND (active_until<=0 OR active_until>=$1))
 ORDER BY suppressionid`, clock)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EventSuppression
	for rows.Next() {
		s, err := scanSuppression(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) GetEventSuppression(ctx context.Context, id uint64) (model.EventSuppression, error) {
	s, err := scanSuppression(p.pool.QueryRow(ctx, `SELECT `+suppressionColumns+` FROM event_suppressions WHERE suppressionid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.EventSuppression{}, ErrNotFound
	}
	return s, err
}

func (p *Postgres) CreateEventSuppression(ctx context.Context, s model.EventSuppression) (model.EventSuppression, error) {
	if err := s.Validate(); err != nil {
		return s, err
	}
	cond, err := marshalJSONB(s.Conditions)
	if err != nil {
		return s, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO event_suppressions (name, conditions, item_id, host_id, trigger_id, tag_key, tag_value, active_until, status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING suppressionid, created_at, updated_at`,
		s.Name, cond, s.ItemID, s.HostID, s.TriggerID, s.TagKey, s.TagValue, s.ActiveUntil, s.Status, s.CreatedBy).Scan(&s.SuppressionID, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func (p *Postgres) UpdateEventSuppression(ctx context.Context, s model.EventSuppression) error {
	if err := s.Validate(); err != nil {
		return err
	}
	cond, err := marshalJSONB(s.Conditions)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE event_suppressions SET name = $1, conditions = $2, item_id = $3, host_id = $4, trigger_id = $5, tag_key = $6, tag_value = $7, active_until = $8, status = $9, updated_at = now()
		WHERE suppressionid = $10`,
		s.Name, cond, s.ItemID, s.HostID, s.TriggerID, s.TagKey, s.TagValue, s.ActiveUntil, s.Status, s.SuppressionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteEventSuppression(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM event_suppressions WHERE suppressionid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const correlationColumns = `correlationid, name, conditions, operations, group_by, group_key, action, status, created_by, created_at, updated_at`

func scanCorrelation(row pgx.Row) (model.EventCorrelation, error) {
	var c model.EventCorrelation
	var cond, ops []byte
	err := row.Scan(&c.CorrelationID, &c.Name, &cond, &ops, &c.GroupBy, &c.GroupKey, &c.Action, &c.Status, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, err
	}
	if c.Conditions, err = unmarshalJSONB(cond); err != nil {
		return c, err
	}
	if c.Operations, err = unmarshalJSONB(ops); err != nil {
		return c, err
	}
	return c, nil
}

func (p *Postgres) ListEventCorrelations(ctx context.Context) ([]model.EventCorrelation, error) {
	return (AlertQueries{p.pool}).ListEventCorrelations(ctx)
}

func (p AlertQueries) ListEventCorrelations(ctx context.Context) ([]model.EventCorrelation, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+correlationColumns+` FROM event_correlations ORDER BY correlationid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EventCorrelation
	for rows.Next() {
		c, err := scanCorrelation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) GetEventCorrelation(ctx context.Context, id uint64) (model.EventCorrelation, error) {
	c, err := scanCorrelation(p.pool.QueryRow(ctx, `SELECT `+correlationColumns+` FROM event_correlations WHERE correlationid = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return model.EventCorrelation{}, ErrNotFound
	}
	return c, err
}

func (p *Postgres) CreateEventCorrelation(ctx context.Context, c model.EventCorrelation) (model.EventCorrelation, error) {
	c.SetDefaults()
	if err := c.Validate(); err != nil {
		return c, err
	}
	cond, err := marshalJSONB(c.Conditions)
	if err != nil {
		return c, err
	}
	ops, err := marshalJSONB(c.Operations)
	if err != nil {
		return c, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO event_correlations (name, conditions, operations, group_by, group_key, action, status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING correlationid, created_at, updated_at`,
		c.Name, cond, ops, c.GroupBy, c.GroupKey, c.Action, c.Status, c.CreatedBy).Scan(&c.CorrelationID, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

func (p *Postgres) UpdateEventCorrelation(ctx context.Context, c model.EventCorrelation) error {
	c.SetDefaults()
	if err := c.Validate(); err != nil {
		return err
	}
	cond, err := marshalJSONB(c.Conditions)
	if err != nil {
		return err
	}
	ops, err := marshalJSONB(c.Operations)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE event_correlations SET name = $1, conditions = $2, operations = $3, group_by = $4, group_key = $5, action = $6, status = $7, updated_at = now()
		WHERE correlationid = $8`,
		c.Name, cond, ops, c.GroupBy, c.GroupKey, c.Action, c.Status, c.CorrelationID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteEventCorrelation(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM event_correlations WHERE correlationid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FindCorrelationRoot возвращает активный root-событие по ключу группировки.
func (p *Postgres) FindCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string) (uint64, error) {
	return (AlertQueries{p.pool}).FindCorrelationRoot(ctx, correlationID, groupKey)
}

func (p AlertQueries) FindCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string) (uint64, error) {
	var root uint64
	err := p.pool.QueryRow(ctx, `
		SELECT cs.root_eventid
		FROM correlation_state cs
		JOIN problem pr ON pr.eventid = cs.root_eventid AND pr.r_eventid IS NULL
		WHERE cs.correlationid = $1 AND cs.group_key = $2 FOR SHARE OF pr`, correlationID, groupKey).Scan(&root)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return root, err
}

// RecordCorrelationRoot записывает root-событие по ключу группировки.
func (p *Postgres) RecordCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string, rootEventID uint64) error {
	return (AlertQueries{p.pool}).RecordCorrelationRoot(ctx, correlationID, groupKey, rootEventID)
}

func (p AlertQueries) RecordCorrelationRoot(ctx context.Context, correlationID uint64, groupKey string, rootEventID uint64) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO correlation_state (correlationid, group_key, root_eventid)
		VALUES ($1, $2, $3)
		ON CONFLICT (correlationid, group_key) DO UPDATE SET root_eventid = EXCLUDED.root_eventid`,
		correlationID, groupKey, rootEventID)
	return err
}

// RecordCorrelationLink записывает связь root -> child.
func (p *Postgres) RecordCorrelationLink(ctx context.Context, correlationID, rootEventID, childEventID uint64) error {
	return (AlertQueries{p.pool}).RecordCorrelationLink(ctx, correlationID, rootEventID, childEventID)
}

func (p AlertQueries) RecordCorrelationLink(ctx context.Context, correlationID, rootEventID, childEventID uint64) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO event_correlation_links (correlationid, root_eventid, child_eventid)
		SELECT $1,$2,$3 WHERE $2::bigint <> $3::bigint AND NOT EXISTS (
 SELECT FROM event_correlation_links WHERE correlationid=$1 AND root_eventid=$2 AND child_eventid=$3)`, correlationID, rootEventID, childEventID)
	return err
}

// ListCorrelationLinks возвращает связи для события (как root, так и child).
func (p *Postgres) ListCorrelationLinks(ctx context.Context, eventID uint64) ([]model.EventCorrelationLink, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT linkid, correlationid, root_eventid, child_eventid, created_at
		FROM event_correlation_links
		WHERE root_eventid = $1 OR child_eventid = $1
		ORDER BY linkid`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EventCorrelationLink
	for rows.Next() {
		var l model.EventCorrelationLink
		if err := rows.Scan(&l.LinkID, &l.CorrelationID, &l.RootEventID, &l.ChildEventID, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (p *Postgres) ListEscalations(ctx context.Context) ([]model.Escalation, error) {
	rows, err := p.pool.Query(ctx, `SELECT escalationid, name, status, repeat_interval, created_by, created_at, updated_at FROM escalations ORDER BY escalationid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Escalation
	for rows.Next() {
		var e model.Escalation
		if err := rows.Scan(&e.EscalationID, &e.Name, &e.Status, &e.RepeatInterval, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *Postgres) GetEscalation(ctx context.Context, id uint64) (model.Escalation, error) {
	var e model.Escalation
	err := p.pool.QueryRow(ctx, `SELECT escalationid, name, status, repeat_interval, created_by, created_at, updated_at FROM escalations WHERE escalationid = $1`, id).
		Scan(&e.EscalationID, &e.Name, &e.Status, &e.RepeatInterval, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Escalation{}, ErrNotFound
	}
	return e, err
}

func (p *Postgres) CreateEscalation(ctx context.Context, e model.Escalation) (model.Escalation, error) {
	if e.RepeatInterval <= 0 {
		e.RepeatInterval = 1800
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO escalations (name, status, repeat_interval, created_by) VALUES ($1, $2, $3, $4)
		RETURNING escalationid, created_at, updated_at`,
		e.Name, e.Status, e.RepeatInterval, e.CreatedBy).Scan(&e.EscalationID, &e.CreatedAt, &e.UpdatedAt)
	return e, err
}

func (p *Postgres) UpdateEscalation(ctx context.Context, e model.Escalation) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE escalations SET name = $1, status = $2, repeat_interval = $3, updated_at = now()
		WHERE escalationid = $4`,
		e.Name, e.Status, e.RepeatInterval, e.EscalationID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteEscalation(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM escalations WHERE escalationid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListEscalationSteps(ctx context.Context, escalationID uint64) ([]model.EscalationStep, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT stepid, escalationid, step, delay, delay_seconds, operationtype, mediatypeid, userid, send_to, severity, subject, message
		FROM escalation_steps WHERE escalationid = $1 ORDER BY step`, escalationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EscalationStep
	for rows.Next() {
		var s model.EscalationStep
		var sendTo []byte
		if err := rows.Scan(&s.StepID, &s.EscalationID, &s.Step, &s.Delay, &s.DelaySeconds, &s.OperationType, &s.MediaTypeID, &s.UserID, &sendTo, &s.Severity, &s.Subject, &s.Message); err != nil {
			return nil, err
		}
		if s.SendTo, err = unmarshalStringSlice(sendTo); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *Postgres) AddEscalationStep(ctx context.Context, s model.EscalationStep) (model.EscalationStep, error) {
	sendTo, err := marshalStringSlice(s.SendTo)
	if err != nil {
		return s, err
	}
	err = p.pool.QueryRow(ctx, `
		INSERT INTO escalation_steps (escalationid, step, delay, delay_seconds, operationtype, mediatypeid, userid, send_to, severity, subject, message)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING stepid`,
		s.EscalationID, s.Step, s.Delay, s.DelaySeconds, s.OperationType, s.MediaTypeID, s.UserID, sendTo, s.Severity, s.Subject, s.Message).Scan(&s.StepID)
	return s, err
}

// HasEscalationStepDelivered проверяет, был ли шаг эскалации успешно доставлен.
func (p *Postgres) HasEscalationStepDelivered(ctx context.Context, alertID uint64, step int) (bool, error) {
	var exists bool
	err := p.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM alert_deliveries WHERE alertid = $1 AND escalation_step = $2 AND status = 1)`,
		alertID, step).Scan(&exists)
	return exists, err
}

// LastEscalationStepDeliveredAt возвращает время последней успешной доставки шага.
func (p *Postgres) LastEscalationStepDeliveredAt(ctx context.Context, alertID uint64, step int) (int64, error) {
	var sentAt int64
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(sent_at), 0) FROM alert_deliveries
		WHERE alertid = $1 AND escalation_step = $2 AND status = 1`, alertID, step).Scan(&sentAt)
	return sentAt, err
}

// ListActiveAlertsByObject возвращает активные уведомления для триггера (objectid).
func (p *Postgres) ListActiveAlertsByObject(ctx context.Context, objectID uint64) ([]model.Alert, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+alertColumns+`
		FROM alerts
		WHERE eventid IN (SELECT eventid FROM problem WHERE objectid = $1 AND r_eventid IS NULL)
		AND status <> 3
		ORDER BY alertid`, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MarkAlertRecovered помечает уведомление как восстановленное.
func (p *Postgres) MarkAlertRecovered(ctx context.Context, alertID uint64) error {
	_, err := p.pool.Exec(ctx, `UPDATE alerts SET status = 3 WHERE alertid = $1`, alertID)
	return err
}

func (p *Postgres) ListNotificationTemplates(ctx context.Context) ([]model.NotificationTemplate, error) {
	rows, err := p.pool.Query(ctx, `SELECT templateid, name, mediatypeid, subject, body, created_at, updated_at FROM notification_templates ORDER BY templateid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.NotificationTemplate
	for rows.Next() {
		var t model.NotificationTemplate
		if err := rows.Scan(&t.TemplateID, &t.Name, &t.MediaTypeID, &t.Subject, &t.Body, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateNotificationTemplate(ctx context.Context, t model.NotificationTemplate) (model.NotificationTemplate, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO notification_templates (name, mediatypeid, subject, body)
		VALUES ($1, $2, $3, $4) RETURNING templateid, created_at, updated_at`,
		t.Name, t.MediaTypeID, t.Subject, t.Body).Scan(&t.TemplateID, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (p *Postgres) DeleteNotificationTemplate(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM notification_templates WHERE templateid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListUserMedia(ctx context.Context, userID uint64) ([]model.UserMedia, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT usermediaid, userid, mediatypeid, sendto, active, severity, period
		FROM user_media WHERE userid = $1 ORDER BY usermediaid`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.UserMedia
	for rows.Next() {
		var u model.UserMedia
		if err := rows.Scan(&u.UserMediaID, &u.UserID, &u.MediaTypeID, &u.SendTo, &u.Active, &u.Severity, &u.Period); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateUserMedia(ctx context.Context, u model.UserMedia) (model.UserMedia, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO user_media (userid, mediatypeid, sendto, active, severity, period)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING usermediaid`,
		u.UserID, u.MediaTypeID, u.SendTo, u.Active, u.Severity, u.Period).Scan(&u.UserMediaID)
	return u, err
}

func (p *Postgres) DeleteUserMedia(ctx context.Context, id uint64) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM user_media WHERE usermediaid = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) ListEventTags(ctx context.Context, eventID uint64) ([]model.EventTag, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT eventtagid, eventid, tag, value
		FROM event_tags WHERE eventid = $1 ORDER BY eventtagid`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.EventTag
	for rows.Next() {
		var t model.EventTag
		if err := rows.Scan(&t.EventTagID, &t.EventID, &t.Tag, &t.Value); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *Postgres) CreateEventTag(ctx context.Context, t model.EventTag) (model.EventTag, error) {
	err := p.pool.QueryRow(ctx, `
		INSERT INTO event_tags (eventid, tag, value) VALUES ($1, $2, $3) RETURNING eventtagid`,
		t.EventID, t.Tag, t.Value).Scan(&t.EventTagID)
	return t, err
}
