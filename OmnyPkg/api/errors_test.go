package api

import (
	"encoding/json"
	"testing"
)

func TestNewErrorJSON(t *testing.T) {
	e := NewError(CodeNotFound, "host not found")
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"error":{"code":"not_found","message":"host not found"}}`
	if string(b) != want {
		t.Fatalf("got %s, want %s", b, want)
	}
}

func TestErrorEnvelopeUnmarshal(t *testing.T) {
	var e ErrorResponse
	if err := json.Unmarshal([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`), &e); err != nil {
		t.Fatal(err)
	}
	if e.Error.Code != CodeUnauthorized || e.Error.Message != "bad token" {
		t.Fatalf("bad unmarshal: %+v", e)
	}
}
