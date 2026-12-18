package ingest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"omny.dev/logs/internal/config"
	pb "omny.dev/proto/logs/v1"
)

func TestControlTarget(t *testing.T) {
	for _, address := range []string{"omny-server:9091", "logs.default.svc:9090", "dns:///logs:9090", "xds:///logs", "[::1]:9090", "127.0.0.1:9090", "a:1,b:2", "unix:///tmp/control", "logs"} {
		c := config.Config{Control: address}
		if got := controlTarget(c); got != address {
			t.Errorf("default resolver: %q became %q", address, got)
		}
		c.ResolveControlOnDial = true
		want := address
		if address == "omny-server:9091" || address == "logs.default.svc:9090" {
			want = "passthrough:///" + address
		}
		if got := controlTarget(c); got != want {
			t.Errorf("on dial: got %q, want %q", got, want)
		}
	}
}

func TestControlReconnectPreservesDefaults(t *testing.T) {
	original := backoff.DefaultConfig
	want := original
	want.MaxDelay = 3 * time.Second
	params := controlConnectParams()
	if params.Backoff != want || params.MinConnectTimeout != 20*time.Second || backoff.DefaultConfig != original {
		t.Fatalf("unexpected control reconnect settings: %+v", params)
	}
}

func TestControlAuthorityOnDial(t *testing.T) {
	const endpoint = "example.com:9091"
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != endpoint || r.TLS.ServerName != "example.com" {
			t.Errorf("authority=%q SNI=%q", r.Host, r.TLS.ServerName)
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Grpc-Status", "12")
		w.WriteHeader(http.StatusOK)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	target := controlTarget(config.Config{Control: endpoint, ResolveControlOnDial: true})
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: roots})),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			if address != endpoint {
				t.Errorf("dial address %q", address)
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err = pb.NewLogsControlClient(conn).Changes(ctx, &pb.Cursor{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("expected test server response, got %v", err)
	}
}
