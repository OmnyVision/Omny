package poller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// maxHTTPResponse — максимальный размер тела ответа HTTP-элемента.
const maxHTTPResponse = 1 << 20 // 1 MiB

// HTTPCollector реализует тип элемента 19 (HTTP agent).
type HTTPCollector struct {
	client *http.Client
}

func NewHTTPCollector() *HTTPCollector {
	return &HTTPCollector{client: &http.Client{Timeout: 10 * time.Second}}
}

func (c *HTTPCollector) Type() int { return model.ItemTypeHTTP }

func (c *HTTPCollector) Collect(ctx context.Context, item model.Item, _ model.Host) (CollectResult, error) {
	url, _ := item.Params["url"].(string)
	if strings.TrimSpace(url) == "" {
		return CollectResult{}, errors.New("http item requires params.url")
	}

	method := strings.ToUpper(stringOr(item.Params["method"], "GET"))
	body := stringOr(item.Params["body"], "")

	// Таймаут и число повторов из item (0 = значения по умолчанию).
	timeout := time.Duration(item.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	retries := item.Retries
	if retries < 0 {
		retries = 0
	}

	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		res, err := c.do(ctx, item, method, url, body, timeout)
		if err == nil {
			return res, nil
		}
		lastErr = err
		// Повторяем только retryable (сетевые/таймаут) ошибки.
		if !res.Retryable {
			return res, err
		}
	}
	return CollectResult{Retryable: true, ErrorClass: "network"}, lastErr
}

func (c *HTTPCollector) do(ctx context.Context, item model.Item, method, url, body string, timeout time.Duration) (CollectResult, error) {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return CollectResult{}, err
	}
	for k, v := range item.Headers {
		req.Header.Set(k, fmt.Sprintf("%v", v))
	}

	resp, err := c.client.Do(req)
	if err != nil {
		// Сетевые/таймаут-ошибки — retryable.
		return CollectResult{Retryable: true, ErrorClass: "network"}, err
	}
	defer resp.Body.Close()

	if expected := item.Params["status_codes"]; expected != nil {
		if !statusMatches(resp.StatusCode, fmt.Sprintf("%v", expected)) {
			return CollectResult{ErrorClass: "config"}, fmt.Errorf("unexpected status %d", resp.StatusCode)
		}
	} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CollectResult{ErrorClass: "config"}, fmt.Errorf("http status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponse))
	if err != nil {
		return CollectResult{Retryable: true, ErrorClass: "network"}, err
	}
	if len(data) >= maxHTTPResponse {
		return CollectResult{ErrorClass: "config"}, errors.New("http response too large")
	}

	return CollectResult{
		Value:     strings.TrimSpace(string(data)),
		ValueType: item.ValueType,
		Timestamp: time.Now().Unix(),
	}, nil
}

func stringOr(v any, def string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return def
}

func statusMatches(status int, spec string) bool {
	for _, p := range strings.Split(spec, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if n, err := strconv.Atoi(p); err == nil && n == status {
			return true
		}
	}
	return false
}
