package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Webhook отправляет JSON-данные по webhook-URL.
type Webhook struct {
	client *http.Client
}

// NewWebhook создаёт отправителя webhook-уведомлений.
func NewWebhook() *Webhook {
	return &Webhook{client: &http.Client{Timeout: 10 * time.Second}}
}

// Send отправляет payload как JSON на url и проверяет код ответа.
func (w *Webhook) Send(ctx context.Context, url string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook status %d", resp.StatusCode)
	}
	return nil
}

// SlackMessage формирует payload для Slack incoming-webhook.
func SlackMessage(text string) map[string]any {
	return map[string]any{"text": text}
}

// TelegramMessage формирует payload для метода sendMessage Telegram.
func TelegramMessage(chatID, text string) map[string]any {
	return map[string]any{"chat_id": chatID, "text": text}
}

// PagerDutyEvent формирует payload события trigger для PagerDuty Events API v2.
func PagerDutyEvent(routingKey, summary, source, severity string) map[string]any {
	return map[string]any{
		"routing_key":  routingKey,
		"event_action": "trigger",
		"payload": map[string]any{
			"summary":  summary,
			"source":   source,
			"severity": severity,
		},
	}
}
