package alerter

import (
	"context"
	"crypto/sha256"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

const (
	defaultMaxRetries = 5
	defaultBackoff    = 30 * time.Second
	defaultBatch      = 100
	defaultInterval   = 5 * time.Second
)

// Alerter периодически обрабатывает pending alerts и доставляет их через media types.
type Alerter struct {
	sender      func(model.MediaType) (notification.Sender, error)
	store       store.Store
	log         zerolog.Logger
	engine      *EscalationEngine
	maxRetries  int
	baseBackoff time.Duration
	batch       int
	interval    time.Duration
}

func New(st store.Store, log zerolog.Logger) *Alerter {
	return &Alerter{
		sender:      notification.NewSender,
		store:       st,
		log:         log,
		engine:      NewEscalationEngine(st),
		maxRetries:  defaultMaxRetries,
		baseBackoff: defaultBackoff,
		batch:       defaultBatch,
		interval:    defaultInterval,
	}
}

// Run запускает цикл доставки до отмены контекста.
func (a *Alerter) Run(ctx context.Context) {
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.processPending(ctx)
		}
	}
}

func (a *Alerter) processPending(ctx context.Context) {
	alerts, err := a.store.ListPendingAlerts(ctx, a.batch)
	if err != nil {
		a.log.Error().Err(err).Msg("list pending alerts")
		return
	}
	for _, alert := range alerts {
		a.deliver(ctx, alert)
	}
}

func (a *Alerter) deliver(ctx context.Context, alert model.Alert) {
	if active, err := a.active(ctx, alert); err != nil || !active {
		return
	}
	if alert.EscalationID != nil {
		a.deliverEscalation(ctx, alert)
		return
	}
	a.deliverNormal(ctx, alert)
}

// deliverEscalation доставляет текущий шаг эскалации (идемпотентно).
func (a *Alerter) deliverEscalation(ctx context.Context, alert model.Alert) {
	step, err := a.engine.Evaluate(ctx, alert)
	if err != nil {
		a.log.Error().Err(err).Uint64("alertid", alert.AlertID).Msg("evaluate escalation")
		return
	}
	if step == nil {
		// Шаг не наступил — перепроверим позже.
		alert.NextAttemptAt = time.Now().Add(a.interval).Unix()
		_ = a.store.UpdateAlert(ctx, alert)
		return
	}

	mtID := step.MediaTypeID
	if mtID == nil {
		mtID = alert.MediaTypeID
	}
	if mtID == nil {
		a.fail(ctx, alert, "no media type for escalation step")
		return
	}
	mt, err := a.store.GetMediaType(ctx, *mtID)
	if err != nil {
		a.log.Error().Err(err).Uint64("alertid", alert.AlertID).Msg("get media type")
		return
	}
	if mt.Status != 0 {
		return
	}
	sender, err := a.sender(mt)
	if err != nil {
		a.fail(ctx, alert, err.Error())
		return
	}

	recipients := step.SendTo
	if len(recipients) == 0 {
		recipients = []string{a.recipient(ctx, alert)}
	}

	if step.Severity != nil && alert.EventID != 0 {
		changed, err := a.store.SetEscalationSeverity(ctx, alert.EventID, *step.Severity)
		if err != nil {
			a.log.Warn().Uint64("eventid", alert.EventID).Msg("set escalation severity")
			return
		}
		if !changed {
			// Recheck to cancel only a still-pending opening.
			a.active(ctx, alert)
			return
		}
	}

	status, err := a.sendStep(ctx, alert, step, *mtID, recipients, sender)
	if err != nil {
		a.log.Warn().Uint64("alertid", alert.AlertID).Int("step", step.Step).Msg("escalation progress unavailable")
		return
	}
	if status == stepStopped {
		return
	}
	delivered := status == stepSent
	now := time.Now().Unix()
	_, err = a.store.CreateAlertDelivery(ctx, model.AlertDelivery{
		AlertID:        alert.AlertID,
		Attempt:        alert.Retries + 1,
		Status:         status,
		SentAt:         now,
		EscalationStep: step.Step,
	})
	if err != nil {
		a.log.Warn().Uint64("alertid", alert.AlertID).Msg("record escalation delivery")
		return
	}

	if !delivered {
		// Retry с экспоненциальным backoff; после лимита — failed.
		alert.Retries++
		if alert.Retries >= a.maxRetries {
			alert.Status = 2
		} else {
			alert.Status = 0
			alert.NextAttemptAt = time.Now().Add(a.backoff(alert.Retries)).Unix()
		}
	} else {
		// Успешный шаг: остаёмся pending до recovery или следующего шага.
		alert.Retries = 0
		alert.NextAttemptAt = time.Now().Add(a.interval).Unix()
	}
	_ = a.store.UpdateAlert(ctx, alert)
}

// deliverNormal доставляет обычное (не-эскалационное) уведомление с retry/backoff.
func (a *Alerter) deliverNormal(ctx context.Context, alert model.Alert) {
	attempt := alert.Retries + 1

	if alert.MediaTypeID == nil {
		a.fail(ctx, alert, "no media type")
		return
	}
	mt, err := a.store.GetMediaType(ctx, *alert.MediaTypeID)
	if err != nil {
		a.log.Error().Err(err).Uint64("alertid", alert.AlertID).Msg("get media type")
		return
	}
	if mt.Status != 0 {
		return
	}
	sender, err := a.sender(mt)
	if err != nil {
		a.fail(ctx, alert, err.Error())
		return
	}

	msg := notification.Message{
		Subject: alert.Subject,
		Body:    alert.Message,
		To:      a.recipient(ctx, alert),
	}

	if active, err := a.active(ctx, alert); err != nil || !active {
		return
	}
	err = sender.Send(ctx, msg)
	if err != nil {
		a.log.Warn().Err(err).Uint64("alertid", alert.AlertID).Msg("alert delivery failed")
		_, _ = a.store.CreateAlertDelivery(ctx, model.AlertDelivery{
			AlertID: alert.AlertID,
			Attempt: attempt,
			Status:  2,
			Error:   err.Error(),
			SentAt:  time.Now().Unix(),
		})
		alert.Retries = attempt
		alert.LastError = err.Error()
		if attempt >= a.maxRetries {
			alert.Status = 2 // failed
		} else {
			alert.Status = 0
			alert.NextAttemptAt = time.Now().Add(a.backoff(attempt)).Unix()
		}
		_ = a.store.UpdateAlert(ctx, alert)
		return
	}

	now := time.Now().Unix()
	_, _ = a.store.CreateAlertDelivery(ctx, model.AlertDelivery{
		AlertID: alert.AlertID,
		Attempt: attempt,
		Status:  1,
		SentAt:  now,
	})
	alert.Status = 1 // sent
	alert.Retries = attempt
	alert.SentAt = now
	alert.LastError = ""
	_ = a.store.UpdateAlert(ctx, alert)
}

// recipient возвращает адрес получателя из настроек пользователя.
func (a *Alerter) recipient(ctx context.Context, alert model.Alert) string {
	if alert.UserID == nil || alert.MediaTypeID == nil {
		return ""
	}
	media, err := a.store.ListUserMedia(ctx, *alert.UserID)
	if err != nil {
		return ""
	}
	for _, m := range media {
		if m.MediaTypeID == *alert.MediaTypeID && m.Active == 0 {
			return m.SendTo
		}
	}
	return ""
}

func (a *Alerter) fail(ctx context.Context, alert model.Alert, reason string) {
	alert.Status = 2
	alert.LastError = reason
	_ = a.store.UpdateAlert(ctx, alert)
}

// backoff возвращает экспоненциальную задержку для попытки (1-based).
func (a *Alerter) backoff(attempt int) time.Duration {
	d := a.baseBackoff
	for i := 1; i < attempt; i++ {
		d *= 2
	}
	return d
}

func (a *Alerter) active(ctx context.Context, alert model.Alert) (bool, error) {
	if alert.EventID == 0 || strings.HasPrefix(alert.DedupeKey, "recovery:") {
		return true, nil
	}
	ok, err := a.store.CheckOpeningAlert(ctx, alert.AlertID, alert.EventID)
	if err != nil {
		a.log.Warn().Uint64("alertid", alert.AlertID).Msg("cannot verify opening before delivery")
	}
	return ok, err
}

const (
	stepStopped = iota
	stepSent
	stepFailed
)

func (a *Alerter) sendStep(ctx context.Context, alert model.Alert, step *model.EscalationStep, media uint64, recipients []string, sender notification.Sender) (int, error) {
	previous, confirmed, err := a.store.EscalationProgress(ctx, alert.AlertID, step.Step)
	if err != nil {
		return stepStopped, err
	}
	sent := make(map[string]bool, len(confirmed))
	for _, key := range confirmed {
		sent[string(key)] = true
	}
	status := stepSent
	for _, to := range recipients {
		key := sha256.Sum256([]byte(strconv.FormatUint(media, 10) + ":" + to))
		if sent[string(key[:])] {
			continue
		}
		active, err := a.active(ctx, alert)
		if err != nil || !active {
			return stepStopped, err
		}
		msg := notification.Message{Subject: step.Subject, Body: step.Message, To: to}
		if err = sender.Send(ctx, msg); err != nil {
			status = stepFailed
			a.log.Warn().Uint64("alertid", alert.AlertID).Int("step", step.Step).Msg("escalation step delivery failed")
			continue
		}
		if err = a.store.ConfirmEscalationRecipient(ctx, alert.AlertID, step.Step, previous, key[:]); err != nil {
			return stepStopped, err
		}
		sent[string(key[:])] = true
	}
	return status, nil
}
