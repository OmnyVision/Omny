package snmptrap

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/rs/zerolog"
	"omny.dev/gateway/internal/config"
	"omny.dev/pkg/protocol"
)

func trapConfig(t *testing.T) config.Traps {
	cfg := config.Default().Traps
	cfg.Path = filepath.Join(t.TempDir(), "q.db")
	cfg.Capacity = 2
	for _, source := range []string{"127.0.0.0/8", "127.0.0.0/24", "127.0.0.1/32", "127.0.0.1"} {
		cfg.Rules = append(cfg.Rules, config.Rule{Source: source, OID: "1.3.6.1", Host: source, Key: "trap", Type: "uint"})
	}
	return cfg
}
func TestRulePriorityAndDuplicate(t *testing.T) {
	cfg := trapConfig(t)
	rules, e := compile(cfg.Rules)
	if e != nil {
		t.Fatal(e)
	}
	for i, s := range []string{"127.0.0.1", "127.0.0.1/32", "127.0.0.0/24", "127.0.0.0/8"} {
		if rules[i].Source != s {
			t.Fatal(rules)
		}
	}
	duplicate := cfg.Rules[1]
	duplicate.Source = "127.0.0.7/24"
	duplicate.OID = ".1.03.6.1"
	if _, err := compile(append(cfg.Rules, duplicate)); err == nil {
		t.Fatal("ambiguous rules accepted")
	}
}
func TestDeliveryAcrossRestart(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	cfg := trapConfig(t)
	cfg.Server = l.Addr().String()
	open := func() *Forwarder {
		f, e := Open(cfg, zerolog.Nop())
		if e != nil {
			t.Fatal(e)
		}
		return f
	}
	run := func(f *Forwarder) func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); f.Run(ctx) }()
		return func() {
			cancel()
			<-done
			if e := f.Close(); e != nil {
				t.Fatal(e)
			}
		}
	}
	f := open()
	send := func(source, oid string, kind gosnmp.Asn1BER, value any) {
		f.Handle(&gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{{Name: oid, Type: kind, Value: value}}}, &net.UDPAddr{IP: net.ParseIP(source)})
	}
	send("192.0.2.1", "1.3.6.1", gosnmp.Integer, 1)
	send("127.0.0.1", "1.3.6.2", gosnmp.Integer, 1)
	send("127.0.0.1", "1.3.6.1", gosnmp.Null, nil)
	send("127.0.0.1", ".1.3.6.1", gosnmp.Integer, 11)
	send("127.0.0.2", "1.3.6.1", gosnmp.Integer, 22)
	send("127.0.0.2", "1.3.6.1", gosnmp.Integer, 33)
	if f.stats.Datagrams.Load() != 6 || f.stats.UnknownSource.Load() != 1 || f.stats.UnknownOID.Load() != 1 || f.stats.TypeError.Load() != 1 || f.stats.Overflow.Load() != 1 {
		t.Fatal("incorrect accounting")
	}
	receive := func() (net.Conn, protocol.SenderDataRequest) {
		l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		var req protocol.SenderDataRequest
		if err = json.NewDecoder(c).Decode(&req); err != nil {
			t.Fatal(err)
		}
		return c, req
	}
	stop := run(f)
	c, first := receive()
	c.Close()
	stop()
	if first.Data[0].Host != "127.0.0.1" || first.Data[0].Value != "11" || first.BatchID == "" {
		t.Fatal(first)
	}
	f = open()
	stop = run(f)
	defer stop()
	c, again := receive()
	if first.BatchID != again.BatchID || first.Data[0] != again.Data[0] {
		t.Fatal("sample changed on restart")
	}
	reply := func(c net.Conn, r protocol.SenderDataRequest, id, status string) {
		e := json.NewEncoder(c).Encode(protocol.InfoResponse{Response: "success", BatchID: r.BatchID, Results: []protocol.SampleResult{{SampleID: id, Status: status}}})
		c.Close()
		if e != nil {
			t.Fatal(e)
		}
	}
	reply(c, again, "wrong-id", "stored")
	c, again = receive()
	if again.Data[0] != first.Data[0] {
		t.Fatal(again)
	}
	reply(c, again, again.BatchID, "retry")
	c, second := receive()
	if second.Data[0].Value != "22" || second.Data[0].Host != "127.0.0.0/24" {
		t.Fatal(second)
	}
	reply(c, second, second.BatchID, "rejected")
	c, again = receive()
	if again.Data[0] != first.Data[0] {
		t.Fatal(again)
	}
	reply(c, again, again.BatchID, "stored")
	until := time.Now().Add(2 * time.Second)
	for f.stats.Stored.Load() != 1 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if f.stats.Stored.Load() != 1 || f.stats.Rejected.Load() != 1 || f.stats.Retry.Load() != 1 || f.stats.TransportError.Load() != 1 {
		t.Fatal("incorrect ack handling")
	}
}
