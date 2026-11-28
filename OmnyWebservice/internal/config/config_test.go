package config

import (
	"strings"
	"testing"
)

func TestValidateMultiError(t *testing.T) {
	err := (Config{}).Validate()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{"listen", "server_url"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in validation error: %q", want, msg)
		}
	}
}

func TestValidateOK(t *testing.T) {
	if err := (Config{Listen: ":8081", ServerURL: "http://localhost:8080"}).Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
