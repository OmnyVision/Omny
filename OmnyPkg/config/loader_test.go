package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testCfg struct {
	Listen    string `yaml:"listen"`
	JWTSecret string `yaml:"jwt_secret"`
}

func (c testCfg) Validate() error {
	v := &Validation{}
	if strings.TrimSpace(c.Listen) == "" {
		v.Addf("listen не задан")
	}
	if strings.TrimSpace(c.JWTSecret) == "" {
		v.Addf("jwt_secret обязателен")
	}
	return v.Err()
}

func TestLoaderLoadEmptyPath(t *testing.T) {
	var cfg testCfg
	if err := (Loader{}).Load(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "" {
		t.Fatalf("unexpected listen: %q", cfg.Listen)
	}
}

func TestLoaderLoadWithEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(path, []byte("listen: \":8080\"\njwt_secret: ${JWT_SECRET}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JWT_SECRET", "test-secret")

	var cfg testCfg
	if err := (Loader{Path: path}).Load(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8080" {
		t.Fatalf("listen = %q", cfg.Listen)
	}
	if cfg.JWTSecret != "test-secret" {
		t.Fatalf("jwt_secret = %q", cfg.JWTSecret)
	}
}

func TestLoaderValidate(t *testing.T) {
	// Валидная конфигурация.
	if err := (Loader{}).Validate(testCfg{Listen: ":8080", JWTSecret: "s"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Обе ошибки видны в одном error.
	err := (Loader{}).Validate(testCfg{})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "listen") || !strings.Contains(msg, "jwt_secret") {
		t.Fatalf("expected both errors, got: %q", msg)
	}
}

func TestValidationErr(t *testing.T) {
	v := &Validation{}
	if v.Err() != nil {
		t.Fatal("empty validation should be nil")
	}
	v.Add(errors.New("a"))
	v.Add(errors.New("b"))
	err := v.Err()
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "a") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("unexpected error: %v", err)
	}
}
