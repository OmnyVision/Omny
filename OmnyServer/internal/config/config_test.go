package config

import (
	"os"
	"path/filepath"
	"testing"

	shared "omny.dev/pkg/config"
)

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Listen != ":8080" {
		t.Fatalf("unexpected listen: %q", cfg.Listen)
	}
	if cfg.Workers.Pollers != 10 {
		t.Fatalf("unexpected pollers: %d", cfg.Workers.Pollers)
	}
}

func TestLoadEmptyPath(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8080" {
		t.Fatalf("unexpected listen: %q", cfg.Listen)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yaml")
	content := "listen: \":9090\"\nworkers:\n  pollers: 3\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":9090" {
		t.Fatalf("unexpected listen: %q", cfg.Listen)
	}
	if cfg.Workers.Pollers != 3 {
		t.Fatalf("unexpected pollers: %d", cfg.Workers.Pollers)
	}
	// Unspecified fields keep defaults.
	if cfg.GRPCListen != ":9090" {
		t.Fatalf("unexpected grpc listen: %q", cfg.GRPCListen)
	}
}

func TestRoleFlags(t *testing.T) {
	if !(Config{}).IsAPI() || !(Config{}).IsWorker() {
		t.Fatal("пустая роль должна быть all (api+worker)")
	}
	if !(Config{Server: shared.Server{Role: "api"}}).IsAPI() || (Config{Server: shared.Server{Role: "api"}}).IsWorker() {
		t.Fatal("role=api: только api")
	}
	if (Config{Server: shared.Server{Role: "worker"}}).IsAPI() || !(Config{Server: shared.Server{Role: "worker"}}).IsWorker() {
		t.Fatal("role=worker: только worker")
	}
	if !(Config{Server: shared.Server{Role: "all"}}).IsAPI() || !(Config{Server: shared.Server{Role: "all"}}).IsWorker() {
		t.Fatal("role=all: api+worker")
	}
}

func TestApplyDeploymentProfile(t *testing.T) {
	cases := []struct {
		profile string
		want    int
	}{
		{"single", 1},
		{"standard", 3},
		{"large", 8},
	}
	for _, c := range cases {
		s := Config{Server: shared.Server{DeploymentProfile: c.profile}}
		s.ApplyDeploymentProfile()
		if s.WorkerCount != c.want {
			t.Fatalf("profile %q: worker_count=%d, want %d", c.profile, s.WorkerCount, c.want)
		}
	}

	// Явный worker_count не перезаписывается профилем.
	s := Config{Server: shared.Server{DeploymentProfile: "standard", WorkerCount: 5}}
	s.ApplyDeploymentProfile()
	if s.WorkerCount != 5 {
		t.Fatalf("явный worker_count перезаписан: %d", s.WorkerCount)
	}
}

func TestValidateRoleAndProfile(t *testing.T) {
	base := Default()
	base.Role = "bogus"
	if err := base.Validate(); err == nil {
		t.Fatal("ожидалась ошибка для неверной роли")
	}

	base = Default()
	base.DeploymentProfile = "bogus"
	if err := base.Validate(); err == nil {
		t.Fatal("ожидалась ошибка для неверного профиля")
	}

	base = Default()
	base.WorkerCount = 3
	base.WorkerID = 5
	if err := base.Validate(); err == nil {
		t.Fatal("ожидалась ошибка для worker_id >= worker_count")
	}
}

func TestIndependentLogsTLS(t *testing.T) {
	cfg := Default()
	cfg.JWTSecret = "test"
	cfg.LogsControlListen = ":19092"
	cfg.LogsControlFingerprint = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := cfg.Validate(); err == nil {
		t.Fatal("standalone listener accepted without logs_tls")
	}
	cfg.LogsTLS = &shared.TLS{Mode: "cert", CAFile: "ca.crt", CertFile: "tls.crt", KeyFile: "tls.key"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("standalone logs TLS with legacy gRPC: %v", err)
	}
	cfg.LogsTLS.InsecureSkipVerify = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("standalone logs TLS accepted unverified peers")
	}
}

func TestProxyLogAddress(t *testing.T) {
	c := Default()
	c.JWTSecret = "test"
	for _, addr := range []string{"", "localhost:9090", "[::1]:9090", " ", "host", "logs:0", "logs:65536"} {
		c.ProxyBindings = map[string]ProxyBinding{"0000000000000000000000000000000000000000000000000000000000000000": {ID: 1, Name: "test", LogsAddress: addr}}
		valid := addr == "" || addr == "localhost:9090" || addr == "[::1]:9090"
		if err := c.Validate(); (err == nil) != valid {
			t.Fatal(addr, err)
		}
	}
}
