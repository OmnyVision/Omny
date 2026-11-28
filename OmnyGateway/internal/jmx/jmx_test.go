package jmx

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"omny.dev/gateway/internal/config"
	gatewayv1 "omny.dev/proto/gateway/v1"
)

func target(address string) *gatewayv1.JMXRequest {
	u, _ := url.Parse(address)
	port, _ := strconv.Atoi(u.Port())
	return &gatewayv1.JMXRequest{Host: u.Hostname(), Port: int32(port), ObjectName: "java:type=a/b!", Attribute: "count!/x"}
}
func TestCollect(t *testing.T) {
	for _, tc := range []struct {
		name                string
		httpStatus          int
		body, value, reason string
		extra               int64
	}{
		{"object", 200, `{"status":200,"value":{"z": 9007199254740993,"a":[2,1]}}`, `{"a":[2,1],"z":9007199254740993}`, "", 0},
		{"string", 200, `{"status":200,"value":" hi "}`, " hi ", "", 0},
		{"application", 200, `{"status":500,"error":"private body"}`, "", "application_status_500", 0},
		{"missing status", 200, `{"value":1}`, "", "missing_status", 0},
		{"missing value", 200, `{"status":200}`, "", "missing_value", 0},
		{"null", 200, `{"status":200,"value":null}`, "", "null_value", 0},
		{"malformed", 200, `{"value":`, "", "invalid_json", 0},
		{"over limit", 200, `{"status":200,"value":3}`, "", "response_too_large", -1},
		{"redirect", 302, "private body", "", "http_status_302", 0},
		{"http error", 403, "private body", "", "http_status_403", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/jolokia/read/java:type=a!/b!!/count!!!/x" {
					t.Errorf("path %q", r.URL.Path)
				}
				u, p, ok := r.BasicAuth()
				if !ok || u != "user" || p != "secret" {
					t.Error("missing authentication")
				}
				if tc.httpStatus == 302 {
					w.Header().Set("Location", "/redirect-target")
				}
				w.WriteHeader(tc.httpStatus)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			cfg := config.Default().Jolokia
			cfg.MaxBytes = int64(len(tc.body)) + tc.extra
			j, err := NewJolokia(cfg)
			if err != nil {
				t.Fatal(err)
			}
			req := target(srv.URL)
			req.Username = "user"
			req.Password = "secret"
			r, err := j.Collect(context.Background(), req)
			if err != nil || r.Success != (tc.reason == "") || r.Error != tc.reason || r.Value != tc.value {
				t.Fatalf("%v %v", r, err)
			}
		})
	}
}
func TestTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":200,"value":8}`) }))
	defer s.Close()
	cfg := config.Default().Jolokia
	cfg.Scheme = "https"
	j, err := NewJolokia(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := j.Collect(context.Background(), target(s.URL))
	if r.Error != "transport_error" {
		t.Fatal(r)
	}
	cfg.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err = os.WriteFile(cfg.CAFile, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = NewJolokia(cfg); err == nil {
		t.Fatal("accepted invalid CA")
	}
	if err = os.WriteFile(cfg.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	j, err = NewJolokia(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, _ = j.Collect(context.Background(), target(s.URL))
	if !r.Success || r.Value != "8" {
		t.Fatal(r)
	}
}
func TestEndpoint(t *testing.T) {
	j, _ := NewJolokia(config.Default().Jolokia)
	r := target("http://[::1]:1234")
	for _, host := range []string{"::1", "[::1]"} {
		r.Host = host
		s, ok := j.endpoint(r)
		u, _ := url.Parse(s)
		if !ok || u.Host != "[::1]:1234" {
			t.Fatal(s)
		}
	}
	for _, host := range []string{"", "[example.org]", "user@localhost", "host:12", "a/b", "a?b"} {
		r.Host = host
		if _, ok := j.endpoint(r); ok {
			t.Fatal(host)
		}
	}
}
func TestCancelReading(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j, _ := NewJolokia(config.Default().Jolokia)
	go func() { <-started; cancel() }()
	r, _ := j.Collect(ctx, target(srv.URL))
	if r.Error != "canceled" {
		t.Fatal(r)
	}
}
