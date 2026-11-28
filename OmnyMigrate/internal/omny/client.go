package omny

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"omny.dev/pkg/api"
	"omny.dev/pkg/protocol"
)

type Client struct {
	base  string
	http  *http.Client
	token string
}

var bearer = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

func New(base, file string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid Omny API URL")
	}
	token, set := os.LookupEnv("OMNY_TOKEN")
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, errors.New("cannot read --token-file")
		}
		token, set = string(b), true
	}
	token = strings.TrimSpace(token)
	if set && !bearer.MatchString(token) {
		return nil, errors.New("empty or invalid Bearer token")
	}
	return &Client{base: strings.TrimRight(u.String(), "/"), token: token, http: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *Client) Base() string { return c.base }

type Host struct {
	HostID      uint64 `json:"hostid,omitempty"`
	Name        string `json:"name"`
	VisibleName string `json:"visible_name"`
	Status      int    `json:"status"`
}

type Item struct {
	ItemID    uint64 `json:"itemid,omitempty"`
	HostID    uint64 `json:"hostid"`
	Name      string `json:"name"`
	Key       string `json:"key"`
	Type      int    `json:"type"`
	ValueType int    `json:"value_type"`
	Delay     string `json:"delay"`
	History   string `json:"history"`
	Trends    string `json:"trends"`
	Units     string `json:"units"`
	Status    int    `json:"status"`
}

type Trigger struct {
	TriggerID   uint64 `json:"triggerid,omitempty"`
	Description string `json:"description"`
	Expression  string `json:"expression"`
	Priority    int    `json:"priority"`
	Status      int    `json:"status"`
}

func (c *Client) CreateHost(ctx context.Context, h Host) (Host, error) {
	var out struct {
		Result Host `json:"result"`
	}
	if err := c.do(ctx, "POST", "/api/v1/hosts", h, &out); err != nil {
		return Host{}, err
	}
	return out.Result, nil
}

func (c *Client) CreateItem(ctx context.Context, it Item) (Item, error) {
	var out struct {
		Result Item `json:"result"`
	}
	if err := c.do(ctx, "POST", "/api/v1/items", it, &out); err != nil {
		return Item{}, err
	}
	return out.Result, nil
}

func (c *Client) CreateTrigger(ctx context.Context, t Trigger) (Trigger, error) {
	var out struct {
		Result Trigger `json:"result"`
	}
	if err := c.do(ctx, "POST", "/api/v1/triggers", t, &out); err != nil {
		return Trigger{}, err
	}
	return out.Result, nil
}

func (c *Client) ListHosts(ctx context.Context) ([]Host, error) {
	return pages[Host](ctx, c, "/api/v1/hosts")
}
func (c *Client) ListItems(ctx context.Context) ([]Item, error) {
	return pages[Item](ctx, c, "/api/v1/items")
}
func pages[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	const limit = 1000
	var all []T
	for {
		var page struct{ Result []T }
		if err := c.do(ctx, "GET", fmt.Sprintf("%s?limit=%d&offset=%d", path, limit, len(all)), nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Result...)
		if len(page.Result) < limit {
			return all, nil
		}
	}
}

func (c *Client) ListTriggers(ctx context.Context) ([]Trigger, error) {
	var out struct {
		Result []Trigger `json:"result"`
	}
	if err := c.do(ctx, "GET", "/api/v1/triggers", nil, &out); err != nil {
		return nil, err
	}
	return out.Result, nil
}

// HistoryValue — одно значение истории для массового импорта.
type HistoryValue struct {
	SampleID  string `json:"sample_id"`
	ItemID    uint64 `json:"itemid"`
	Clock     int64  `json:"clock"`
	NS        int64  `json:"ns"`
	ValueType int    `json:"value_type"`
	Value     string `json:"value"`
}

type ImportAck struct {
	BatchID string `json:"batch_id"`
	Results []protocol.SampleResult
}

func (c *Client) Destination(ctx context.Context) (string, error) {
	var out struct {
		Result struct {
			Version     int
			Destination string
		}
	}
	if err := c.do(ctx, "GET", "/api/v1/history/import-info", nil, &out); err != nil {
		return "", fmt.Errorf("check resumable import support: %w", err)
	}
	if out.Result.Version != 1 || out.Result.Destination == "" {
		return "", errors.New("server lacks acknowledged history import v1")
	}
	return out.Result.Destination, nil
}
func (c *Client) ImportHistory(ctx context.Context, destination, id string, values []HistoryValue) ([]protocol.SampleResult, error) {
	var out struct{ Result ImportAck }
	err := c.do(ctx, "POST", "/api/v1/history/import", map[string]any{"destination": destination, "batch_id": id, "values": values}, &out)
	if err != nil {
		return nil, err
	}
	if out.Result.BatchID != id {
		return nil, errors.New("missing or mismatched batch acknowledgement")
	}
	positions := make(map[string]int, len(values))
	results := make([]protocol.SampleResult, len(values))
	for i, v := range values {
		positions[v.SampleID] = i
		results[i] = protocol.SampleResult{SampleID: v.SampleID, Status: "missing"}
	}
	for _, r := range out.Result.Results {
		i, ok := positions[r.SampleID]
		if !ok {
			return nil, errors.New("unexpected or duplicate sample acknowledgement")
		}
		switch r.Status {
		case "stored", "retry", "rejected":
		default:
			r.Status = "unknown"
		}
		delete(positions, r.SampleID)
		results[i] = r
	}
	return results, nil
}
func (c *Client) Summary(ctx context.Context, item uint64, from, till int64) (api.HistorySummary, error) {
	var out struct{ Result api.HistorySummary }
	err := c.do(ctx, "GET", fmt.Sprintf("/api/v1/history/summary?itemid=%d&from=%d&till=%d", item, from, till), nil, &out)
	return out.Result, err
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, &buf)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		hint := ""
		switch resp.StatusCode {
		case 401:
			hint = ": a valid Bearer token is required"
		case 403:
			if method == "GET" {
				hint = ": read access required"
			} else {
				hint = ": config_admin or admin role required"
			}
		}
		return fmt.Errorf("omny api %s %s: HTTP %d%s", method, req.URL.EscapedPath(), resp.StatusCode, hint)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
