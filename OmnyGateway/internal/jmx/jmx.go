package jmx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	gatewayv1 "omny.dev/proto/gateway/v1"
)

// Backend собирает значение одного JMX-атрибута.
type Backend interface {
	Collect(ctx context.Context, req *gatewayv1.JMXRequest) (*gatewayv1.JMXResponse, error)
}

// Jolokia — JMX-бэкенд, работающий через HTTP-агент Jolokia.
type Jolokia struct {
	client *http.Client
}

func NewJolokia() *Jolokia {
	return &Jolokia{client: &http.Client{Timeout: 5 * time.Second}}
}

// Collect читает JMX-атрибут через REST API Jolokia.
func (j *Jolokia) Collect(ctx context.Context, req *gatewayv1.JMXRequest) (*gatewayv1.JMXResponse, error) {
	path := fmt.Sprintf("http://%s:%d/jolokia/read/%s/%s",
		req.GetHost(), req.GetPort(),
		url.PathEscape(req.GetObjectName()), url.PathEscape(req.GetAttribute()))

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if req.GetUsername() != "" {
		httpReq.SetBasicAuth(req.GetUsername(), req.GetPassword())
	}

	resp, err := j.client.Do(httpReq)
	if err != nil {
		return &gatewayv1.JMXResponse{Success: false, Error: err.Error()}, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return &gatewayv1.JMXResponse{
			Success: false,
			Error:   fmt.Sprintf("jolokia status %d", resp.StatusCode),
		}, nil
	}

	var body struct {
		Value any `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return &gatewayv1.JMXResponse{Success: false, Error: err.Error()}, nil
	}

	return &gatewayv1.JMXResponse{
		Success: true,
		Value:   fmt.Sprintf("%v", body.Value),
	}, nil
}
