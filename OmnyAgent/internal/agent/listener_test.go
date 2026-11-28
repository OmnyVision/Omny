package agent

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

type testPlugin struct{}

func (testPlugin) Keys() []string                                            { return []string{"test.key"} }
func (testPlugin) Execute(context.Context, string, []string) (string, error) { return "42", nil }

func newTestListener() *Listener {
	return NewListener(plugin.NewRegistry(testPlugin{}), config.Default(), zerolog.Nop())
}

func TestHandleJSON(t *testing.T) {
	l := newTestListener()
	server, client := net.Pipe()
	defer client.Close()
	go l.handle(t.Context(), server)

	_, _ = client.Write([]byte(`{"request":"test.key"}` + "\n"))
	line, err := bufio.NewReader(client).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}

	var resp protocol.PassiveResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Response != "42" {
		t.Fatalf("got %q, want 42", resp.Response)
	}
}

func TestHandlePlain(t *testing.T) {
	l := newTestListener()
	server, client := net.Pipe()
	defer client.Close()
	go l.handle(t.Context(), server)

	_, _ = client.Write([]byte("test.key\n"))
	line, err := bufio.NewReader(client).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != "42\n" {
		t.Fatalf("got %q, want \"42\\n\"", line)
	}
}

func TestHandleUnsupported(t *testing.T) {
	l := newTestListener()
	server, client := net.Pipe()
	defer client.Close()
	go l.handle(t.Context(), server)

	_, _ = client.Write([]byte(`{"request":"unknown.key"}` + "\n"))
	line, _ := bufio.NewReader(client).ReadBytes('\n')

	var resp protocol.PassiveResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatal(err)
	}
	if !protocol.IsNotSupported(resp.Response) {
		t.Fatalf("expected not supported, got %q", resp.Response)
	}
}

func TestHandleDenyKey(t *testing.T) {
	cfg := config.Default()
	cfg.DenyKey = []string{"test.*"}
	l := NewListener(plugin.NewRegistry(testPlugin{}), cfg, zerolog.Nop())

	server, client := net.Pipe()
	defer client.Close()
	go l.handle(t.Context(), server)

	_, _ = client.Write([]byte(`{"request":"test.key"}` + "\n"))
	line, _ := bufio.NewReader(client).ReadBytes('\n')

	var resp protocol.PassiveResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatal(err)
	}
	if !protocol.IsNotSupported(resp.Response) {
		t.Fatalf("expected not supported, got %q", resp.Response)
	}
}

func TestFramedPassiveCheck(t *testing.T) {
	for _, key := range []string{"test.key", "unknown.key"} {
		server, client := net.Pipe()
		go newTestListener().handle(t.Context(), server)
		value, err := protocol.ZBXD.Poll(client, key, time.Second, 1<<20)
		client.Close()
		if key == "test.key" && (value != "42" || err != nil) {
			t.Fatal(value, err)
		}
		if key == "unknown.key" && err == nil {
			t.Fatal("missing check error")
		}
	}
}

func TestPassiveAccessPolicy(t *testing.T) {
	for _, tc := range []struct {
		server, pattern string
		allowed         bool
	}{
		{"127.0.0.1", "test.key", true}, {"::1,127.0.0.0/24", "t?st.*", true}, {"127.0.0.1", "xest.key", false}, {"192.0.2.1", "*", false}, {"", "*", false},
	} {
		l := newTestListener()
		l.cfg.Server = tc.server
		l.cfg.AllowKey = []string{tc.pattern}
		ln, err := l.Listen("127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- l.Serve(ctx, ln) }()
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(conn, "test.key\n")
		result, _ := io.ReadAll(conn)
		conn.Close()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if (strings.TrimSpace(string(result)) == "42") != tc.allowed {
			t.Fatalf("%+v got %q", tc, result)
		}
	}
	l := newTestListener()
	l.cfg.DenyKey = []string{"xest.key"}
	if !l.allowed("test.key") {
		t.Fatal("unrelated literal denied")
	}
}

func TestFramedCheckDeadline(t *testing.T) {
	l := newTestListener()
	p := stuckPlugin{started: make(chan struct{}, 1), release: make(chan struct{})}
	defer close(p.release)
	l.registry = plugin.NewRegistry(p)
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go l.handle(ctx, server)
	_, err := protocol.ZBXD.Poll(client, "test.key", time.Second, 65536)
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatal(err)
	}
}

func TestSlowHandshakeDoesNotBlockAccept(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	l := newTestListener()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, tls.NewListener(ln, fixture.TLS)) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	slow, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	pool := x509.NewCertPool()
	pool.AddCert(fixture.Certificate())
	fast, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", ln.Addr().String(), &tls.Config{RootCAs: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer fast.Close()
	fast.SetDeadline(time.Now().Add(time.Second))
	value, err := protocol.ZBXD.Poll(fast, "test.key", time.Second, 65536)
	if err != nil || value != "42" {
		t.Fatal(value, err)
	}
}

type stuckPlugin struct {
	testPlugin
	started chan struct{}
	release chan struct{}
}

func (p stuckPlugin) Execute(context.Context, string, []string) (string, error) {
	p.started <- struct{}{}
	<-p.release
	return "", nil
}

func TestShutdownWithUninterruptiblePlugin(t *testing.T) {
	p := stuckPlugin{started: make(chan struct{}, 20), release: make(chan struct{})}
	defer close(p.release)
	l := newTestListener()
	l.registry = plugin.NewRegistry(p)
	ln, err := l.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, ln) }()
	for range 20 {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err = io.WriteString(c, "test.key\n"); err != nil {
			t.Fatal(err)
		}
	}
	for range 8 {
		select {
		case <-p.started:
		case <-time.After(time.Second):
			t.Fatal("plugin never started")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for blocked plugin")
	}
	if len(p.started) != 0 {
		t.Fatal("worker bound exceeded")
	}
}

func TestLiteralPeerBeforeDNS(t *testing.T) {
	var calls atomic.Int32
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		calls.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	l := newTestListener()
	for _, entry := range []string{"127.0.0.1", "127.0.0.0/24"} {
		l.cfg.Server = "slow.invalid," + entry
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		ok := l.trustedPeer(ctx, netip.MustParseAddr("127.0.0.1"), resolver)
		cancel()
		if !ok || calls.Load() != 0 {
			t.Fatal("DNS used for literal match")
		}
	}
}

func TestPassiveCPUWithinOneSecond(t *testing.T) {
	l := newTestListener()
	l.registry = plugin.NewRegistry(plugin.NewSystemPlugin(t.Context()))
	server, client := net.Pipe()
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	go l.handle(ctx, server)
	deadline, _ := ctx.Deadline()
	client.SetDeadline(deadline)
	raw, err := protocol.ZBXD.Poll(client, "system.cpu.util", time.Second, 65536)
	if err != nil {
		t.Fatal(err)
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value < 0 || value > 100 {
		t.Fatal(raw, err)
	}
}
