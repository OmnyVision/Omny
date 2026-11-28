package agent

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/agent/internal/config"
	"omny.dev/agent/internal/plugin"
	"omny.dev/pkg/protocol"
)

type testPlugin struct{}

func (testPlugin) Keys() []string                           { return []string{"test.key"} }
func (testPlugin) Execute(string, []string) (string, error) { return "42", nil }

func newTestListener() *Listener {
	return NewListener(plugin.NewRegistry(testPlugin{}), config.Default(), zerolog.Nop())
}

func TestHandleJSON(t *testing.T) {
	l := newTestListener()
	server, client := net.Pipe()
	defer client.Close()
	go l.handle(server)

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
	go l.handle(server)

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
	go l.handle(server)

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
	go l.handle(server)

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
		go newTestListener().handle(server)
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
