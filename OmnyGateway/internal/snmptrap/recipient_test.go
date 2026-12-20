package snmptrap

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/rs/zerolog"
	"omny.dev/gateway/internal/config"
	"omny.dev/pkg/protocol"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func listener(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	t.Cleanup(func() { l.Close() })
	return l
}

func openQueue(t *testing.T, c config.Traps) *Forwarder {
	t.Helper()
	f, err := Open(c, zerolog.Nop())
	check(t, err)
	return f
}

func enqueue(f *Forwarder, v int) {
	f.Handle(&gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{{Name: ".1.3.6.1", Type: gosnmp.Integer, Value: v}}}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
}

func contents(t *testing.T, c config.Traps) string {
	t.Helper()
	b, e := os.ReadFile(c.Path)
	check(t, e)
	return string(b)
}

func startSender(t *testing.T, f *Forwarder) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("sender hung")
		}
		check(t, f.Close())
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("sender did not reach expected state")
		}
		time.Sleep(time.Millisecond)
	}
}

func exchange(t *testing.T, f *Forwarder, l net.Listener, status string) protocol.SenderDataRequest {
	t.Helper()
	defer startSender(t, f)()
	if tcp, ok := l.(*net.TCPListener); ok {
		check(t, tcp.SetDeadline(time.Now().Add(2*time.Second)))
	}
	conn, e := l.Accept()
	check(t, e)
	defer conn.Close()
	check(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	var r protocol.SenderDataRequest
	check(t, json.NewDecoder(conn).Decode(&r))
	if len(r.Data) != 1 || r.BatchID == "" || r.BatchID != r.Data[0].SampleID {
		t.Fatal(r)
	}
	if status != "" {
		check(t, json.NewEncoder(conn).Encode(protocol.InfoResponse{Response: "success", BatchID: r.BatchID, Results: []protocol.SampleResult{{SampleID: r.BatchID, Status: status}}}))
		eventually(t, func() bool { return f.stats.Stored.Load()+f.stats.Rejected.Load() == 1 })
	}
	return r
}

func refuseRecipient(t *testing.T, c config.Traps, l *net.TCPListener, status string) {
	t.Helper()
	before := contents(t, c)
	f, err := Open(c, zerolog.Nop())
	if err == nil {
		if status == "no-rules" {
			status = "stored"
		}
		r := exchange(t, f, l, status)
		t.Fatalf("foreign delivery %s", r.BatchID)
	}
	if !errors.Is(err, errMismatch) || !strings.Contains(err.Error(), "trap queue recipient mismatch") || contents(t, c) != before {
		t.Fatalf("unexpected refusal or changed queue: %v", err)
	}
	check(t, l.SetDeadline(time.Now().Add(30*time.Millisecond)))
	conn, err := l.Accept()
	if err == nil {
		conn.Close()
		t.Fatal("unexpected connection")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRecipientDelivery(t *testing.T) {
	for _, status := range []string{"stored", "rejected", "no-rules"} {
		t.Run(status, func(t *testing.T) {
			a, b := listener(t), listener(t)
			c := trapConfig(t)
			c.Server = a.Addr().String()
			f := openQueue(t, c)
			enqueue(f, 77)
			original := exchange(t, f, a, "")
			if status == "no-rules" {
				c.Rules = nil
			}
			c.Server = b.Addr().String()
			refuseRecipient(t, c, b, status)
			c.Server = a.Addr().String()
			if replay := exchange(t, openQueue(t, c), a, "stored"); !reflect.DeepEqual(original, replay) || original.Data[0].Value != "77" {
				t.Fatal("replay changed")
			}
			c.Server = b.Addr().String()
			f = openQueue(t, c)
			check(t, f.Close())
			empty := snapshot(t, c.Path)
			if empty.sequence != 1 || len(empty.keys) != 0 {
				t.Fatal("rebind reset sequence or retained data")
			}
			state, err := Status(c.Path)
			check(t, err)
			if state.Recipient != c.Server || state.Pending != 0 {
				t.Fatal(state)
			}
			c.Rules = trapConfig(t).Rules
			f = openQueue(t, c)
			enqueue(f, 88)
			check(t, f.Close())
			c.Server = a.Addr().String()
			refuseRecipient(t, c, a, "stored")
			c.Server = b.Addr().String()
			if r := exchange(t, openQueue(t, c), b, "stored"); r.Data[0].Value != "88" {
				t.Fatal(r)
			}
		})
	}
}

func TestRecipientCountersOnly(t *testing.T) {
	c := config.Traps{Path: trapConfig(t).Path}
	f := openQueue(t, c)
	enqueue(f, 1)
	check(t, f.Close())
	if _, err := os.Stat(c.Path); !errors.Is(err, os.ErrNotExist) || f.stats.UnknownSource.Load() != 1 {
		t.Fatal(err)
	}
}

func TestRecipientAddresses(t *testing.T) {
	c := trapConfig(t)
	c.Server = "node.invalid:010051"
	f := openQueue(t, c)
	enqueue(f, 77)
	check(t, f.Close())
	c.Server = "node.invalid:10051"
	check(t, openQueue(t, c).Close())
	original := contents(t, c)
	for _, server := range []string{"node.invalid.:10051", "NODE.invalid:10051", "node:10051", "alias.invalid:10051", "node.invalid:10052", "127.0.0.1:10051", "[::1]:10051", "[fe80::1%en0]:10051", "[fe80::1%en1]:10051"} {
		key, e := endpoint(server)
		check(t, e)
		if key != server {
			t.Fatal(key)
		}
		other := c
		other.Server = server
		if _, err := Open(other, zerolog.Nop()); !errors.Is(err, errMismatch) {
			t.Fatal(server, err)
		}
	}
	for _, server := range []string{"", ":1", "bad host:1", "node:0", "node:65536", "node:+1", "node:tcp", "[:::]:1", "::1:1", "[x]:1", "user@host:1"} {
		other := c
		other.Server = server
		if _, err := Open(other, zerolog.Nop()); !errors.Is(err, errAddress) {
			t.Fatal(server, err)
		}
	}
	invalid := c
	invalid.TLS.Mode = "cert"
	if _, err := Open(invalid, zerolog.Nop()); err == nil {
		t.Fatal("invalid TLS accepted")
	}
	invalid = trapConfig(t)
	invalid.Path = c.Path
	invalid.Rules[0].OID = "bad"
	if _, err := Open(invalid, zerolog.Nop()); err == nil {
		t.Fatal("invalid rule accepted")
	}
	if original != contents(t, c) {
		t.Fatal("queue changed")
	}
	check(t, openQueue(t, c).Close())
}

func TestRecipientBadFile(t *testing.T) {
	for _, data := range []string{"", "other file"} {
		c := trapConfig(t)
		check(t, os.WriteFile(c.Path, []byte(data), 0600))
		c.Rules = nil
		if _, e := Open(c, zerolog.Nop()); e == nil {
			t.Fatal("opened nonqueue")
		}
		if AdoptLegacy(c, c.Server) == nil || contents(t, c) != data {
			t.Fatal("changed nonqueue")
		}
		if _, e := Status(c.Path); e == nil {
			t.Fatal("status accepted nonqueue")
		}
		c.Path += "/child"
		if _, e := Open(c, zerolog.Nop()); e == nil {
			t.Fatal("ignored inaccessible path")
		}
	}
}
