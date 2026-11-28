package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestBaseEmbedding(t *testing.T) {
	// Server и Proxy встраивают Base; поля logging/tls должны продвигаться.
	var s Server
	if err := yaml.Unmarshal([]byte("logging:\n  level: debug\ntls:\n  cert_file: /c.pem\n"), &s); err != nil {
		t.Fatal(err)
	}
	if s.Logging.Level != "debug" {
		t.Fatalf("logging.level = %q", s.Logging.Level)
	}
	if s.TLS.CertFile != "/c.pem" {
		t.Fatalf("tls.cert_file = %q", s.TLS.CertFile)
	}

	var p Proxy
	if err := yaml.Unmarshal([]byte("logging:\n  level: warn\n"), &p); err != nil {
		t.Fatal(err)
	}
	if p.Logging.Level != "warn" {
		t.Fatalf("proxy logging.level = %q", p.Logging.Level)
	}
}

func TestServerValidateMultiError(t *testing.T) {
	err := (Server{}).Validate()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{"listen", "trapper_listen", "jwt_secret", "pollers"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in validation error: %q", want, msg)
		}
	}
}

func TestAgentProductionWireModes(t *testing.T) {
	cfg := Agent{Profile: "production", ListenPort: 10050, Hostname: "vm", ServerActive: "omny", QueueDir: "queue", QueueBytes: 1024, ActiveFormat: "zbxd"}
	for _, mode := range []string{"psk", " OMNY_PSK ", "cert", "zabbix_psk", "unencrypted", "invalid"} {
		cfg.TLSAccept, cfg.TLSConnect = mode, mode
		want := mode == "psk" || mode == " OMNY_PSK " || mode == "cert"
		if err := cfg.Validate(); (err == nil) != want {
			t.Fatalf("%q: %v", mode, err)
		}
	}
	cfg.TLSAccept, cfg.TLSConnect = "cert", "cert"
	cfg.ActiveFormat = "unknown"
	if cfg.Validate() == nil {
		t.Fatal("accepted unknown outgoing format")
	}
}
