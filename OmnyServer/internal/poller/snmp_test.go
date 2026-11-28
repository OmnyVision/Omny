package poller

import "testing"

func TestStringParam(t *testing.T) {
	params := map[string]any{"host": "10.0.0.1", "empty": ""}
	if got := stringParam(params, "host", "def"); got != "10.0.0.1" {
		t.Fatalf("host = %q", got)
	}
	if got := stringParam(params, "missing", "def"); got != "def" {
		t.Fatalf("missing = %q", got)
	}
	if got := stringParam(params, "empty", "def"); got != "def" {
		t.Fatalf("empty should fall back to default, got %q", got)
	}
}

func TestInt32Param(t *testing.T) {
	params := map[string]any{"port": float64(161), "retries": "3", "n": 5}
	if got := int32Param(params, "port", 0); got != 161 {
		t.Fatalf("port = %d", got)
	}
	if got := int32Param(params, "retries", 0); got != 3 {
		t.Fatalf("retries = %d", got)
	}
	if got := int32Param(params, "n", 0); got != 5 {
		t.Fatalf("n = %d", got)
	}
	if got := int32Param(params, "missing", 42); got != 42 {
		t.Fatalf("missing = %d", got)
	}
}
