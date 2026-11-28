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
	for _, want := range []string{"grpc_listen", "snmptrap_listen"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in validation error: %q", want, msg)
		}
	}
}

func TestValidateOK(t *testing.T) {
	if err := (Config{GRPCListen: ":9091", SNMPTrapListen: ":162"}).Validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
