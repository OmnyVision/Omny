package alerting

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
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

// newID генерирует случайный идентификатор для idempotency key.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
