package alerting

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

// Alerter сопоставляет события с действиями и создаёт уведомления.
type Alerter struct {
	store store.Store
	log   zerolog.Logger
}

func New(st store.Store, log zerolog.Logger) *Alerter {
	return &Alerter{store: st, log: log}
}

// ProcessEvent обрабатывает новое событие проблемы: находит подходящие действия
// и создаёт уведомления (alerts) для их операций.
func (a *Alerter) ProcessEvent(ctx context.Context, pr model.Problem) error {
	ev := a.buildEventContext(ctx, pr)

	// Корреляция: вторичные события не создают отдельных уведомлений.
	corr := NewCorrelationEngine(a.store)
	res, err := corr.Correlate(ctx, CorrelationInput{
		EventID:   pr.EventID,
		TriggerID: pr.ObjectID,
		HostID:    ev.HostID,
		Tags:      ev.Tags,
	})
	if err != nil {
		a.log.Error().Err(err).Uint64("eventid", pr.EventID).Msg("correlate event")
	} else if !res.IsRoot {
		a.log.Info().Uint64("eventid", pr.EventID).Bool("linked", res.Linked).Bool("suppressed", res.Suppressed).Msg("event correlated (not root)")
		return nil
	}

	// Maintenance: подавляет уведомления, но событие/проблема сохраняются.
	if a.inMaintenance(ctx) {
		a.log.Info().Uint64("eventid", pr.EventID).Msg("notifications suppressed by maintenance")
		return nil
	}

	// Правила подавления событий.
	suppressions, err := a.store.ListEventSuppressions(ctx)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, s := range suppressions {
		if s.Status != 0 {
			continue
		}
		if matchSuppression(s, ev, now) {
			a.log.Info().Uint64("eventid", pr.EventID).Str("rule", s.Name).Msg("event suppressed")
			return nil
		}
	}

	actions, err := a.store.ListActions(ctx)
	if err != nil {
		return err
	}

	vars := map[string]string{
		notification.MacroTriggerName: pr.Name,
		notification.MacroEventID:     strconv.FormatUint(pr.EventID, 10),
	}

	for _, act := range actions {
		if act.Status != 0 {
			continue
		}
		conds, err := a.store.ListActionConditions(ctx, act.ActionID)
		if err != nil {
			return err
		}
		if !MatchConditions(conds, ev) {
			continue
		}
		ops, err := a.store.ListActionOperations(ctx, act.ActionID)
		if err != nil {
			return err
		}
		// notify-операции: каждая — независимая доставка.
		for _, op := range ops {
			if op.OpType == "recovery" {
				continue // recovery обрабатывается отдельно
			}
			dedupe := fmt.Sprintf("%d:%d:%d", pr.EventID, act.ActionID, op.OperationID)
			exists, err := a.store.AlertExistsByDedupeKey(ctx, dedupe)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			alert := model.Alert{
				EventID:        pr.EventID,
				ActionID:       act.ActionID,
				MediaTypeID:    op.MediaTypeID,
				UserID:         op.UserID,
				Status:         0,
				NextAttemptAt:  time.Now().Unix(),
				DedupeKey:      dedupe,
				IdempotencyKey: newID(),
				Subject:        notification.ExpandMacros(op.Subject, vars),
				Message:        notification.ExpandMacros(op.Message, vars),
			}
			if _, err := a.store.CreateAlert(ctx, alert); err != nil {
				a.log.Error().Err(err).Uint64("eventid", pr.EventID).Msg("create alert")
			}
		}
		// Эскалация: отдельный alert, шаги доставляет escalation engine.
		if act.EscalationID != nil {
			dedupe := fmt.Sprintf("%d:%d:esc:%d", pr.EventID, act.ActionID, *act.EscalationID)
			exists, err := a.store.AlertExistsByDedupeKey(ctx, dedupe)
			if err != nil {
				return err
			}
			if !exists {
				alert := model.Alert{
					EventID:        pr.EventID,
					ActionID:       act.ActionID,
					EscalationID:   act.EscalationID,
					Status:         0,
					NextAttemptAt:  time.Now().Unix(),
					DedupeKey:      dedupe,
					IdempotencyKey: newID(),
					Subject:        notification.ExpandMacros(pr.Name, vars),
					Message:        notification.ExpandMacros(pr.Name, vars),
				}
				if _, err := a.store.CreateAlert(ctx, alert); err != nil {
					a.log.Error().Err(err).Uint64("eventid", pr.EventID).Msg("create escalation alert")
				}
			}
		}
	}
	return nil
}

// ProcessRecovery обрабатывает восстановление проблемы: помечает активные alerts
// как recovered и выполняет recovery-операции действий.
func (a *Alerter) ProcessRecovery(ctx context.Context, objectID uint64, name string, severity int) error {
	// Помечаем активные alerts как recovered.
	alerts, err := a.store.ListActiveAlertsByObject(ctx, objectID)
	if err != nil {
		return err
	}
	for _, al := range alerts {
		if err := a.store.MarkAlertRecovered(ctx, al.AlertID); err != nil {
			a.log.Error().Err(err).Uint64("alertid", al.AlertID).Msg("mark alert recovered")
		}
	}

	// Выполняем recovery-операции.
	ev := EventContext{Severity: severity, Name: name}
	actions, err := a.store.ListActions(ctx)
	if err != nil {
		return err
	}
	vars := map[string]string{
		notification.MacroTriggerName: name,
	}
	for _, act := range actions {
		if act.Status != 0 {
			continue
		}
		conds, err := a.store.ListActionConditions(ctx, act.ActionID)
		if err != nil {
			return err
		}
		if !MatchConditions(conds, ev) {
			continue
		}
		ops, err := a.store.ListActionOperations(ctx, act.ActionID)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if op.OpType != "recovery" {
				continue
			}
			// Применяем recovery-флаги (ack/close/set-severity).
			a.applyRecoveryFlags(ctx, objectID, op)

			dedupe := fmt.Sprintf("recovery:%d:%d:%d", objectID, act.ActionID, op.OperationID)
			exists, err := a.store.AlertExistsByDedupeKey(ctx, dedupe)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			alert := model.Alert{
				EventID:        0,
				ActionID:       act.ActionID,
				MediaTypeID:    op.MediaTypeID,
				UserID:         op.UserID,
				Status:         0,
				NextAttemptAt:  time.Now().Unix(),
				DedupeKey:      dedupe,
				IdempotencyKey: newID(),
				Subject:        "[RECOVERED] " + notification.ExpandMacros(op.Subject, vars),
				Message:        notification.ExpandMacros(op.Message, vars),
			}
			if _, err := a.store.CreateAlert(ctx, alert); err != nil {
				a.log.Error().Err(err).Uint64("objectid", objectID).Msg("create recovery alert")
			}
		}
	}
	return nil
}

// applyRecoveryFlags применяет ack/close/set-severity для recovery-операции.
func (a *Alerter) applyRecoveryFlags(ctx context.Context, objectID uint64, op model.ActionOperation) {
	if op.AckProblem {
		pr, err := a.store.GetOpenProblemByObject(ctx, objectID)
		if err == nil {
			if err := a.store.AckProblem(ctx, pr.EventID); err != nil {
				a.log.Error().Err(err).Uint64("eventid", pr.EventID).Msg("ack problem")
			}
		}
	}
	if op.CloseProblem {
		if err := a.store.CloseProblem(ctx, objectID, time.Now().Unix()); err != nil {
			a.log.Error().Err(err).Uint64("objectid", objectID).Msg("close problem")
		}
	}
	if op.SetSeverity != nil {
		pr, err := a.store.GetOpenProblemByObject(ctx, objectID)
		if err == nil {
			if err := a.store.UpdateProblemSeverityByEvent(ctx, pr.EventID, *op.SetSeverity); err != nil {
				a.log.Error().Err(err).Uint64("eventid", pr.EventID).Msg("set problem severity")
			}
		}
	}
}

// buildEventContext разрешает hostid и теги триггера для события.
func (a *Alerter) buildEventContext(ctx context.Context, pr model.Problem) EventContext {
	ev := EventContext{
		EventID:   pr.EventID,
		Severity:  pr.Severity,
		Name:      pr.Name,
		TriggerID: pr.ObjectID,
		Tags:      map[string]string{},
	}
	if pr.ObjectID != 0 {
		if hostID, err := a.store.GetHostIDByTrigger(ctx, pr.ObjectID); err == nil {
			ev.HostID = hostID
		}
		if tags, err := a.store.GetTriggerTags(ctx, pr.ObjectID); err == nil {
			ev.Tags = tags
		}
	}
	return ev
}

// inMaintenance возвращает true, если сейчас действует окно обслуживания
// (с учётом time period, если задан).
func (a *Alerter) inMaintenance(ctx context.Context) bool {
	windows, err := a.store.ListActiveMaintenanceWindows(ctx)
	if err != nil {
		return false
	}
	now := time.Now()
	for _, w := range windows {
		if w.TimePeriodID == nil {
			return true
		}
		tp, err := a.store.GetTimePeriod(ctx, *w.TimePeriodID)
		if err != nil {
			continue
		}
		if TimePeriodIsActive(ParseTimePeriodEntries(tp.Config), now) {
			return true
		}
	}
	return false
}

// newID генерирует случайный идентификатор для idempotency key.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
