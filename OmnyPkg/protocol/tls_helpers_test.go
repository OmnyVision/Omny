package protocol

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func handshake(server, client *tls.Config) error {
	a, b := net.Pipe()
	defer b.Close()
	a.SetDeadline(time.Now().Add(time.Second))
	b.SetDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() { defer a.Close(); done <- tls.Server(a, server).Handshake() }()
	err := tls.Client(b, client).Handshake()
	if err != nil {
		b.Close()
	}
	serverErr := <-done
	if err != nil {
		return err
	}
	return serverErr
}

func TestPSKMutualAuth(t *testing.T) {
	p := PSK{"agent", "secret"}
	for _, accept := range []string{"psk", "omny_psk"} {
		for _, connect := range []string{"psk", "omny_psk"} {
			t.Run(accept+"/"+connect, func(t *testing.T) {
				server, err := ServerTLSConfig(accept, p, nil)
				if err != nil {
					t.Fatal(err)
				}
				client, err := ClientTLSConfig(connect, p, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := handshake(server, client); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func assertPSKRejected(t *testing.T, wrong PSK) {
	t.Helper()
	server, err := ServerTLSConfig("omny_psk", PSK{"agent", "secret"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ClientTLSConfig("psk", wrong, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = handshake(server, client); err == nil {
		t.Fatal("mismatched credentials accepted")
	}
}
func TestPSKWrongSecret(t *testing.T)   { assertPSKRejected(t, PSK{"agent", "wrong"}) }
func TestPSKWrongIdentity(t *testing.T) { assertPSKRejected(t, PSK{"other", "secret"}) }

func TestRejectNativePSK(t *testing.T) {
	p := PSK{}

	if _, err := ServerTLSConfig("zabbix_psk", p, nil); err == nil {
		t.Fatal("native PSK accepted")
	}
	if _, err := ClientTLSConfig("zabbix_psk", p, nil); err == nil {
		t.Fatal("native PSK accepted")
	}
}

func TestCertificateModeHandshake(t *testing.T) {
	pair, _, err := pskCertificate(PSK{"agent", "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c := Cert{ServerName: "agent", KeyFile: filepath.Join(dir, "key"), CertFile: filepath.Join(dir, "cert")}
	c.CAFile = c.CertFile
	if err = os.WriteFile(c.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(c.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	server, err := ServerTLSConfig("cert", PSK{}, &c)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ClientTLSConfig("cert", PSK{}, &c)
	if err != nil {
		t.Fatal(err)
	}
	if err := handshake(server, client); err != nil {
		t.Fatal(err)
	}
}

// TestUnencryptedReturnsNil проверяет, что unencrypted-режим не создаёт TLS-конфиг.
func TestUnencryptedReturnsNil(t *testing.T) {
	cfg, err := ServerTLSConfig(ModeUnencrypted, PSK{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		t.Fatal("expected nil config for unencrypted")
	}
	cfg, err = ClientTLSConfig(ModeUnencrypted, PSK{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != nil {
		t.Fatal("expected nil config for unencrypted")
	}
}

// TestResolveSecret проверяет чтение секрета из файла и env.
func TestResolveSecret(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/psk.secret"
	if err := os.WriteFile(file, []byte("my-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveSecret(file, "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "my-secret" {
		t.Fatalf("got %q, want my-secret", got)
	}

	t.Setenv("OMNY_TEST_PSK", "env-secret")
	got, err = ResolveSecret("", "OMNY_TEST_PSK")
	if err != nil {
		t.Fatal(err)
	}
	if got != "env-secret" {
		t.Fatalf("got %q, want env-secret", got)
	}

	if _, err := ResolveSecret("", ""); err == nil {
		t.Fatal("expected error for missing secret")
	}
}
