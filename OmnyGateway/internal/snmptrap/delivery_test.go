package snmptrap

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"omny.dev/pkg/protocol"
)

func TestTrapAcknowledgements(t *testing.T) {
	l := listener(t)
	c := trapConfig(t)
	c.Server = l.Addr().String()
	f := openQueue(t, c)
	enqueue(f, 77)
	enqueue(f, 88)
	enqueue(f, 99)
	if f.stats.Overflow.Load() != 1 {
		t.Fatal("quota")
	}
	check(t, f.Close())
	before := snapshot(t, c.Path)
	if len(before.keys) != 2 || before.sequence != 2 {
		t.Fatal(before.sequence)
	}
	for _, kind := range []string{"batch", "sample", "extra", "json", "retry"} {
		t.Run(kind, func(t *testing.T) {
			f := openQueue(t, c)
			stop := startSender(t, f)
			check(t, l.SetDeadline(time.Now().Add(2*time.Second)))
			conn, err := l.Accept()
			check(t, err)
			defer conn.Close()
			check(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
			var r protocol.SenderDataRequest
			check(t, json.NewDecoder(conn).Decode(&r))
			result := protocol.SampleResult{Status: "stored", SampleID: r.BatchID}
			ack := protocol.InfoResponse{Response: "success", BatchID: r.BatchID, Results: []protocol.SampleResult{result}}
			switch kind {
			case "batch":
				ack.BatchID += "x"
			case "sample":
				ack.Results[0].SampleID += "x"
			case "extra":
				ack.Results = append(ack.Results, result)
			case "retry":
				ack.Results[0].Status = "retry"
			}
			if kind == "json" {
				_, err = conn.Write([]byte("{\n"))
			} else {
				err = json.NewEncoder(conn).Encode(ack)
			}
			check(t, err)
			eventually(t, func() bool { return f.stats.TransportError.Load()+f.stats.Retry.Load() == 1 })
			stop()
			after := snapshot(t, c.Path)
			if kind == "retry" {
				if after.sequence != 3 || !reflect.DeepEqual(after.values, []string{before.values[1], before.values[0]}) {
					t.Fatal("retry changed payload or order")
				}
			} else if !reflect.DeepEqual(before, after) {
				t.Fatal("removed without ACK")
			}
		})
	}
}

func TestTrapCancellation(t *testing.T) {
	l := listener(t)
	c := trapConfig(t)
	c.Server = l.Addr().String()
	f := openQueue(t, c)
	enqueue(f, 1)
	stop := startSender(t, f)
	check(t, l.SetDeadline(time.Now().Add(2*time.Second)))
	conn, err := l.Accept()
	check(t, err)
	defer conn.Close()
	check(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	var r protocol.SenderDataRequest
	check(t, json.NewDecoder(conn).Decode(&r))
	done := make(chan struct{})
	go func() {
		defer close(done)
		pdu := gosnmp.SnmpPDU{Name: "1.3.6.1", Type: gosnmp.Integer, Value: 77}
		f.Handle(&gosnmp.SnmpPacket{Variables: []gosnmp.SnmpPDU{pdu, pdu}}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	}()
	for range 20 {
		f.Metrics(httptest.NewRecorder(), nil)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("network blocked writers")
	}
	start := time.Now()
	stop()
	t.Log("shutdown", time.Since(start))
	if f.stats.Overflow.Load() != 1 || len(snapshot(t, c.Path).keys) != 2 {
		t.Fatal("lost pending data")
	}
	check(t, openQueue(t, c).Close())
}

func TestTrapTLS(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	cert := fixture.TLS.Certificates[0]
	fixture.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	check(t, err)
	c := trapConfig(t)
	c.TLS.Mode = "cert"
	c.TLS.CertFile = c.Path + ".crt"
	c.TLS.KeyFile = c.Path + ".key"
	c.TLS.CAFile = c.TLS.CertFile
	check(t, os.WriteFile(c.TLS.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
	check(t, os.WriteFile(c.TLS.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	l := listener(t)
	c.Server = l.Addr().String()
	c.TLS.ServerName = "wrong.invalid"
	f := openQueue(t, c)
	enqueue(f, 77)
	check(t, f.Close())
	original := contents(t, c)
	server := tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	f = openQueue(t, c)
	stop := startSender(t, f)
	check(t, l.SetDeadline(time.Now().Add(2*time.Second)))
	conn, e := server.Accept()
	check(t, e)
	check(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
	if conn.(*tls.Conn).Handshake() == nil {
		t.Fatal("wrong name accepted")
	}
	conn.Close()
	eventually(t, func() bool { return f.stats.TransportError.Load() == 1 })
	stop()
	if contents(t, c) != original {
		t.Fatal("queue changed on TLS error")
	}
	c.TLS.ServerName = "127.0.0.1"
	check(t, l.SetDeadline(time.Now().Add(2*time.Second)))
	r := exchange(t, openQueue(t, c), server, "stored")
	if r.Data[0].Value != "77" {
		t.Fatal(r)
	}
}
