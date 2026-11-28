package jmx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"omny.dev/gateway/internal/config"
	gatewayv1 "omny.dev/proto/gateway/v1"
)

type Backend interface {
	Collect(context.Context, *gatewayv1.JMXRequest) (*gatewayv1.JMXResponse, error)
}

type Jolokia struct {
	client *http.Client
	scheme string
	limit  int64
}

func NewJolokia(cfg config.Jolokia) (*Jolokia, error) {
	if cfg.Scheme != "http" && cfg.Scheme != "https" {
		return nil, errors.New("invalid jolokia.scheme")
	}
	if cfg.MaxBytes < 1 || cfg.MaxBytes == math.MaxInt64 {
		return nil, errors.New("invalid jolokia.max_response_bytes")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CAFile != "" {
		if cfg.Scheme != "https" {
			return nil, errors.New("jolokia.ca_file requires https")
		}
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid jolokia.ca_file")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &Jolokia{scheme: cfg.Scheme, limit: cfg.MaxBytes, client: &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

var dnsLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
var jolokiaEscape = strings.NewReplacer("!", "!!", "/", "!/", "\"", "!\"")

func (j *Jolokia) endpoint(req *gatewayv1.JMXRequest) (string, bool) {
	host := strings.TrimSpace(req.GetHost())
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		ip, err := netip.ParseAddr(host[1 : len(host)-1])
		if err != nil || !ip.Is6() {
			return "", false
		}
		host = ip.String()
	}
	if _, err := netip.ParseAddr(host); err != nil {
		if len(host) > 254 {
			return "", false
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if !dnsLabel.MatchString(label) {
				return "", false
			}
		}
	}
	if req.GetPort() < 1 || req.GetPort() > 65535 || req.GetAttribute() == "" || req.GetObjectName() == "" {
		return "", false
	}
	u := url.URL{Scheme: j.scheme, Host: net.JoinHostPort(host, strconv.Itoa(int(req.GetPort()))), Path: "/jolokia/read/" + jolokiaEscape.Replace(req.GetObjectName()) + "/" + jolokiaEscape.Replace(req.GetAttribute())}
	return u.String(), true
}

func failure(code string) (*gatewayv1.JMXResponse, error) {
	return &gatewayv1.JMXResponse{Error: code}, nil
}
func networkFailure(err error) (*gatewayv1.JMXResponse, error) {
	switch {
	case errors.Is(err, context.Canceled):
		return failure("canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return failure("deadline_exceeded")
	default:
		return failure("transport_error")
	}
}
func (j *Jolokia) Collect(ctx context.Context, req *gatewayv1.JMXRequest) (*gatewayv1.JMXResponse, error) {
	path, ok := j.endpoint(req)
	if !ok {
		return failure("invalid_request")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return failure("invalid_request")
	}
	if req.GetUsername() != "" {
		request.SetBasicAuth(req.GetUsername(), req.GetPassword())
	}
	resp, err := j.client.Do(request)
	if err != nil {
		return networkFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return failure(fmt.Sprintf("http_status_%d", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, j.limit+1))
	if err != nil {
		return networkFailure(err)
	}
	if int64(len(data)) > j.limit {
		return failure("response_too_large")
	}
	var body struct {
		Status *int
		Error  string
		Value  json.RawMessage
	}
	if json.Unmarshal(data, &body) != nil {
		return failure("invalid_json")
	}
	if body.Status == nil {
		return failure("missing_status")
	}
	if *body.Status != 200 || body.Error != "" {
		return failure(fmt.Sprintf("application_status_%d", *body.Status))
	}
	if body.Value == nil {
		return failure("missing_value")
	}
	if string(body.Value) == "null" {
		return failure("null_value")
	}
	var value string
	if body.Value[0] == '"' {
		if json.Unmarshal(body.Value, &value) != nil {
			return failure("invalid_json")
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(body.Value))
		decoder.UseNumber()
		var parsed any
		if decoder.Decode(&parsed) != nil {
			return failure("invalid_json")
		}
		compact, err := json.Marshal(parsed)
		if err != nil {
			return failure("invalid_json")
		}
		value = string(compact)
	}
	return &gatewayv1.JMXResponse{Success: true, Value: value}, nil
}
