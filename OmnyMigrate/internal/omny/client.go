package omny

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type Client struct {
	base string
	http *http.Client
}

// New создаёт клиента API Omny по переданному базовому URL (например, "http://localhost:8080").
func New(base string) *Client {
	return &Client{base: base, http: &http.Client{}}
}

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
	var out struct {
		Result []Host `json:"result"`
	}
	if err := c.do(ctx, "GET", "/api/v1/hosts", nil, &out); err != nil {
		return nil, err
	}
	return out.Result, nil
}

func (c *Client) ListItems(ctx context.Context) ([]Item, error) {
	var out struct {
		Result []Item `json:"result"`
	}
	if err := c.do(ctx, "GET", "/api/v1/items", nil, &out); err != nil {
		return nil, err
	}
	return out.Result, nil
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
	ItemID    uint64 `json:"itemid"`
	Clock     int64  `json:"clock"`
	NS        int64  `json:"ns"`
	ValueType int    `json:"value_type"`
	Value     string `json:"value"`
}

// ImportHistory массово импортирует значения истории.
func (c *Client) ImportHistory(ctx context.Context, values []HistoryValue) error {
	body := struct {
		Values []HistoryValue `json:"values"`
	}{Values: values}
	return c.do(ctx, "POST", "/api/v1/history/import", body, nil)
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
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("omny api %s %s: status %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
