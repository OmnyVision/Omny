//go:build cgo

package agent

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"
	shared "omny.dev/pkg/config"
	"omny.dev/pkg/protocol"
)

// Issue separate client and server identities under an ephemeral test CA.
func routeCertificates(t *testing.T) (client, server shared.TLS) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, typ string, der []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "route test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := write("ca.pem", "CERTIFICATE", der)
	issue := func(name string, serial int64, usage x509.ExtKeyUsage) shared.TLS {
		t.Helper()
		pub, leaf, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
		if usage == x509.ExtKeyUsageServerAuth {
			cert.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, ca, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := x509.MarshalPKCS8PrivateKey(leaf)
		if err != nil {
			t.Fatal(err)
		}
		return shared.TLS{Mode: "cert", CAFile: caPath, CertFile: write(name+".pem", "CERTIFICATE", der), KeyFile: write(name+".key", "PRIVATE KEY", secret)}
	}
	return issue("vm", 2, x509.ExtKeyUsageClientAuth), issue("logs", 3, x509.ExtKeyUsageServerAuth)
}

func TestLogRouteMTLS(t *testing.T) {
	client, server := routeCertificates(t)
	other, _ := routeCertificates(t)
	t.Run("invalid local config", func(t *testing.T) {
		for _, test := range []struct {
			name string
			edit func(*shared.TLS)
		}{
			{"missing key", func(c *shared.TLS) { c.KeyFile = "" }},
			{"missing certificate", func(c *shared.TLS) { c.CertFile = "" }},
			{"missing CA", func(c *shared.TLS) { c.CAFile = "" }},
			{"verification disabled", func(c *shared.TLS) { c.InsecureSkipVerify = true }},
		} {
			t.Run(test.name, func(t *testing.T) {
				cfg := routeConfig()
				cfg.Logs.Address, cfg.Logs.TLS = logsA, client
				test.edit(&cfg.Logs.TLS)
				if _, err := NewScheduler(nil, cfg, zerolog.Nop(), nil); err == nil {
					t.Fatal("invalid TLS settings accepted")
				}
			})
		}
		cfg := routeConfig()
		cfg.Logs.Address, cfg.Logs.TLS = "invalid", client
		if _, err := NewScheduler(nil, cfg, zerolog.Nop(), nil); err == nil {
			t.Fatal("invalid local address accepted")
		}
	})
	serverTLS, err := server.ServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name             string
		format           protocol.Format
		ca, nameOverride string
		success          bool
	}{
		{"line", protocol.Line, client.CAFile, "", true}, {"zbxd", protocol.ZBXD, client.CAFile, "", true},
		{"wrong CA", protocol.Line, other.CAFile, "", false}, {"wrong SAN", protocol.Line, client.CAFile, "other.test", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			cfg := routeConfig()
			cfg.Logs.Address, cfg.Logs.TLS = listener.Addr().String(), client
			cfg.Logs.TLS.CAFile, cfg.Logs.TLS.ServerName = tc.ca, tc.nameOverride
			cfg.ActiveFormat = string(tc.format)
			path := filepath.Join(t.TempDir(), "agent.db")
			s, closeQ := routeScheduler(t, path, cfg)
			defer closeQ()
			pings := 0
			s.exchange = func(req, reply any) error {
				if req.(delivery).Request != "agent data" {
					t.Fatal("log reached ServerActive")
				}
				pings++
				return stored(req, reply)
			}
			entry := queueLog(t, s)
			checkSchedule(t, s, routeSchedule(logsA), false)
			sendBatch(t, s, "log data")
			checkPendingLog(t, s, entry)
			s.collect(t.Context())
			sendBatch(t, s, "agent data")
			if pings != 1 {
				t.Fatal(pings)
			}
			checkSchedule(t, s, routeSchedule(cfg.Logs.Address), false)
			done := make(chan error, 1)
			go func() { done <- receiveRouteLog(listener, tc.format, entry) }()
			err = s.deliver(t.Context(), "log data")
			listener.Close()
			serverErr := <-done
			if tc.success {
				st, stErr := s.store.Status(t.Context())
				if err != nil || serverErr != nil || stErr != nil || st.Bytes != 0 || st.Logs != 0 {
					t.Fatal(st, err, serverErr, stErr)
				}
			} else {
				var verification *tls.CertificateVerificationError
				if !errors.As(err, &verification) || serverErr == nil {
					t.Fatal(err, serverErr)
				}
				st, stErr := s.store.Status(t.Context())
				if stErr != nil || st.Logs != 1 {
					t.Fatal(st, stErr)
				}
				db := inspectQueue(t, path)
				var n int
				if err := db.QueryRow("SELECT n FROM attempts WHERE id=?", entry.SampleID).Scan(&n); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
		})
	}
}

func receiveRouteLog(listener net.Listener, format protocol.Format, entry protocol.LogEntry) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	b, err := format.Read(conn, 1<<20)
	if err != nil {
		return err
	}
	chains := conn.(*tls.Conn).ConnectionState().VerifiedChains
	if len(chains) == 0 || chains[0][0].Subject.CommonName != entry.Host {
		return errors.New("unverified client identity")
	}
	var d delivery
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	want, _ := json.Marshal(entry)
	if d.Host != entry.Host || d.Request != "log data" || len(d.Data) != 1 || !bytes.Equal(d.Data[0], want) {
		return fmt.Errorf("unexpected log batch %+v", d)
	}
	var ack protocol.InfoResponse
	if err := stored(d, &ack); err != nil {
		return err
	}
	return (protocol.Reply{Writer: conn, Format: format}).JSON(ack)
}
