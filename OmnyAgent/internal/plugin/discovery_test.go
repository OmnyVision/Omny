package plugin

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFSDiscovery(t *testing.T) {
	raw, err := fsDiscovery(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Fatal("empty discovery JSON")
	}
	var entries []map[string]string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, raw)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one filesystem")
	}
	for _, e := range entries {
		name, ok := e["{#FSNAME}"]
		if !ok || !strings.HasPrefix(name, "/") {
			t.Fatalf("bad entry: %v", e)
		}
	}
}

func TestDiscoveryPluginExecute(t *testing.T) {
	p := NewDiscoveryPlugin()
	raw, err := p.Execute(t.Context(), "vfs.fs.discovery", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "[") {
		t.Fatalf("expected JSON array, got %q", raw)
	}
}
