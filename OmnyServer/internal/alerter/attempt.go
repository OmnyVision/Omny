package alerter

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/notification"
	"omny.dev/server/internal/store"
)

func (a *Alerter) attempt(ctx context.Context, d store.Delivery) (store.DeliveryResult, error) {
	r := store.DeliveryResult{Retries: d.Retries, Delay: a.interval}
	if err := a.store.CheckDelivery(ctx, d); err != nil {
		return r, err
	}
	media := d.MediaTypeID
	msg := notification.Message{Subject: d.Subject, Body: d.Message, ID: d.IdempotencyKey}
	var step *model.EscalationStep
	var recipients []string
	var err error
	if d.EscalationID != nil {
		step, err = a.engine.Evaluate(ctx, d.Alert)
		if err != nil {
			return a.deferRead(d, r, "step_read", err), nil
		}
		if step == nil {
			return r, nil
		}
		r.Step = step.Step
		if step.MediaTypeID != nil {
			media = step.MediaTypeID
		}
		recipients = step.SendTo
		msg.Subject, msg.Body = step.Subject, step.Message
	}
	if media == nil {
		r.Status = 2
		r.Failure = "missing_media"
		a.report(d, r.Step, r.Failure, nil)
		return r, nil
	}
	mt, err := a.store.GetMediaType(ctx, *media)
	if err != nil {
		return a.deferRead(d, r, "media_read", err), nil
	}
	if mt.Status != 0 {
		r.Delay = time.Minute
		r.Failure = "media_disabled"
		return r, nil
	}
	var sender notification.Sender
	if a.sender != nil {
		sender, err = a.sender(mt)
	} else {
		sender, err = notification.NewSenderContext(ctx, mt)
	}
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return a.deferRead(d, r, "dns", err), nil
	}
	if err != nil || sender == nil {
		r.Status = 2
		r.Failure = "invalid_sender"
		a.report(d, r.Step, r.Failure, nil)
		return r, nil
	}
	if len(recipients) == 0 {
		to, err := a.recipient(ctx, d.Alert)
		if err != nil {
			return a.deferRead(d, r, "recipient_read", err), nil
		}
		// Deleting a user clears the FK but must not turn a targeted recovery into a direct send.
		if strings.HasPrefix(d.DedupeKey, "recovery:v2:") && strings.TrimSpace(to) == "" && (mt.Type == "smtp" || d.RecipientRequired || d.UserID != nil) {
			r.Status = 2
			r.Failure = "missing_recipient"
			a.report(d, 0, r.Failure, nil)
			return r, nil
		}
		recipients = []string{to}
	}
	return a.sendRecipients(ctx, d, r, deliveryRoute{step: step, media: *media, sender: sender, message: msg, recipients: recipients})
}

type deliveryRoute struct {
	step       *model.EscalationStep
	media      uint64
	sender     notification.Sender
	message    notification.Message
	recipients []string
}

func (a *Alerter) sendRecipients(ctx context.Context, d store.Delivery, r store.DeliveryResult, route deliveryRoute) (store.DeliveryResult, error) {
	step, msg := route.step, route.message
	var err error
	var previous uint64
	sent := map[string]bool{}
	if step != nil {
		var confirmed [][]byte
		previous, confirmed, err = a.store.BeginEscalationCycle(ctx, d, *step)
		if err != nil {
			a.report(d, r.Step, "cycle_start", err)
			return r, err
		}
		for _, key := range confirmed {
			sent[string(key)] = true
		}
	}
	failed := false
	for _, to := range route.recipients {
		key := sha256.Sum256([]byte(strconv.FormatUint(route.media, 10) + ":" + to))
		if sent[string(key[:])] {
			continue
		}
		if step != nil {
			id := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%d:%x:%d", len(d.IdempotencyKey), d.IdempotencyKey, r.Step, key, previous)))
			msg.ID = fmt.Sprintf("%x", id)
		}
		msg.To = to
		if err = a.store.CheckDelivery(ctx, d); err != nil {
			return r, err
		}
		if err = ctx.Err(); err != nil {
			return r, err
		}
		send, cancel := context.WithTimeout(ctx, 90*time.Second)
		err = route.sender.Send(send, msg)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return r, ctx.Err()
			}
			failed = true
			a.report(d, r.Step, "send_failed", nil)
			continue
		}
		if step != nil {
			// Send has acknowledged this recipient. Only the receipt may
			// outlive cancellation, never the next send.
			confirm, stop := context.WithTimeout(context.WithoutCancel(ctx), sqlBudget)
			err = a.store.ConfirmEscalationRecipient(confirm, d, *step, previous, key[:])
			stop()
			if err != nil {
				a.report(d, r.Step, "confirm", err)
				return r, err
			}
			sent[string(key[:])] = true
		}
	}
	return outcome(r, step != nil, failed), nil
}

func outcome(r store.DeliveryResult, escalation, failed bool) store.DeliveryResult {
	r.Retries++
	if failed {
		r.Outcome = 2
		r.Failure = "send_failed"
		if r.Retries >= defaultMaxRetries {
			r.Status = 2
		} else {
			r.Delay = defaultBackoff << max(0, r.Retries-1)
		}
	} else {
		r.Outcome = 1
		if escalation {
			r.Retries = 0
		} else {
			r.Status = 1
		}
	}
	return r
}

func (a *Alerter) deferRead(d store.Delivery, r store.DeliveryResult, stage string, err error) store.DeliveryResult {
	a.report(d, r.Step, stage, err)
	r.Delay = defaultBackoff
	r.Failure = stage
	return r
}

func (a *Alerter) recipient(ctx context.Context, alert model.Alert) (string, error) {
	if alert.UserID == nil || alert.MediaTypeID == nil {
		return "", nil
	}
	media, err := a.store.ListUserMedia(ctx, *alert.UserID)
	if err != nil {
		return "", err
	}
	for _, m := range media {
		if m.MediaTypeID == *alert.MediaTypeID && m.Active == 0 {
			return m.SendTo, nil
		}
	}
	return "", nil
}
