package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// WebhookSender отправляет JSON-уведомление на URL.
type WebhookSender struct {
	url     string
	method  string
	headers map[string]string
	client  *http.Client
}

func newWebhookSender(ctx context.Context, cfg map[string]any) (*WebhookSender, error) {
	rawURL := strVal(cfg, "url")
	if rawURL == "" {
		return nil, fmt.Errorf("webhook media type requires 'url'")
	}
	if err := checkWebhookURL(ctx, rawURL); err != nil {
		return nil, err
	}
	method := strVal(cfg, "method")
	if method == "" {
		method = http.MethodPost
	}
	headers := map[string]string{}
	if h, ok := cfg["headers"].(map[string]any); ok {
		for k, v := range h {
			if s, ok := v.(string); ok {
				headers[k] = s
			}
		}
	}
	return &WebhookSender{
		url:     rawURL,
		method:  method,
		headers: headers,
		client:  &http.Client{Timeout: 10 * time.Second},
	}, nil
}

// validateWebhookURL запрещает SSRF: loopback, private, link-local и multicast адреса.
func validateWebhookURL(rawURL string) error {
	return checkWebhookURL(context.Background(), rawURL)
}

func checkWebhookURL(ctx context.Context, rawURL string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid webhook url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("webhook url scheme must be http/https")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("webhook url has no host")
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("webhook url host not resolvable: %w", err)
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return fmt.Errorf("webhook url resolves to a non-public address (%s)", ip)
		}
	}
	return nil
}

func (w *WebhookSender) Send(ctx context.Context, msg Message) error {
	payload, err := json.Marshal(map[string]string{
		"subject": msg.Subject,
		"body":    msg.Body,
		"to":      msg.To,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, w.method, w.url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range w.headers {
		req.Header.Set(k, v)
	}
	if msg.ID != "" {
		req.Header.Set("Idempotency-Key", msg.ID)
		// Do not let the transport replay a POST with an ambiguous response.
		req.GetBody = nil
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}
