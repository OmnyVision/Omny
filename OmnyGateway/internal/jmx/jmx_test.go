package jmx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	gatewayv1 "omny.dev/proto/gateway/v1"
)

func TestJolokiaCollect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/jolokia/read/") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"value":{"used":12345},"status":200}`))
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())

	backend := NewJolokia()
	resp, err := backend.Collect(context.Background(), &gatewayv1.JMXRequest{
		Host:       u.Hostname(),
		Port:       int32(port),
		ObjectName: "java.lang:type=Memory",
		Attribute:  "HeapMemoryUsage",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.GetSuccess() {
		t.Fatalf("success = false, error = %q", resp.GetError())
	}
	if resp.GetValue() != "map[used:12345]" {
		t.Fatalf("value = %q", resp.GetValue())
	}
}

func TestJolokiaErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	backend := NewJolokia()
	resp, err := backend.Collect(context.Background(), &gatewayv1.JMXRequest{
		Host:       u.Hostname(),
		Port:       int32(port),
		ObjectName: "java.lang:type=Memory",
		Attribute:  "HeapMemoryUsage",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetSuccess() {
		t.Fatal("expected failure")
	}
}
