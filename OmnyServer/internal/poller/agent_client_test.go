package poller

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"omny.dev/pkg/protocol"
)

// fakeAgent runs a minimal passive agent server for one request.
func fakeAgent(t *testing.T, response protocol.PassiveResponse) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var req protocol.PassiveRequest
		_ = json.Unmarshal(line, &req)

		out, _ := json.Marshal(response)
		_, _ = conn.Write(append(out, '\n'))
	}()
	return ln.Addr().String()
}

func TestAgentClientJSON(t *testing.T) {
	addr := fakeAgent(t, protocol.PassiveResponse{Response: "0.42"})
	client := NewAgentClient(addr, 2*time.Second)

	got, err := client.Get(context.Background(), "system.cpu.load[all,avg1]")
	if err != nil {
		t.Fatal(err)
	}
	if got != "0.42" {
		t.Fatalf("got %q, want 0.42", got)
	}
}

func TestAgentClientPlainFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		_, _ = reader.ReadBytes('\n')
		_, _ = conn.Write([]byte("123\n"))
	}()

	client := NewAgentClient(ln.Addr().String(), 2*time.Second)
	got, err := client.Get(context.Background(), "system.uptime")
	if err != nil {
		t.Fatal(err)
	}
	if got != "123" {
		t.Fatalf("got %q, want 123", got)
	}
}
