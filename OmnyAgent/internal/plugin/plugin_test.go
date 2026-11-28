package plugin

import (
	"context"
	"testing"
	"time"
)

func TestParseKey(t *testing.T) {
	cases := []struct {
		key    string
		name   string
		params []string
	}{
		{"system.uptime", "system.uptime", nil},
		{"system.cpu.load[all,avg1]", "system.cpu.load", []string{"all", "avg1"}},
		{"vfs.fs.size[/,free]", "vfs.fs.size", []string{"/", "free"}},
		{"proc.num[nginx]", "proc.num", []string{"nginx"}},
		{"key[]", "key", nil},
	}
	for _, c := range cases {
		name, params := ParseKey(c.key)
		if name != c.name {
			t.Errorf("ParseKey(%q) name = %q, want %q", c.key, name, c.name)
		}
		if len(params) != len(c.params) {
			t.Errorf("ParseKey(%q) params = %v, want %v", c.key, params, c.params)
			continue
		}
		for i := range params {
			if params[i] != c.params[i] {
				t.Errorf("ParseKey(%q) params[%d] = %q, want %q", c.key, i, params[i], c.params[i])
			}
		}
	}
}

func TestMatchKey(t *testing.T) {
	cases := []struct {
		pattern string
		key     string
		want    bool
	}{
		{"*", "system.uptime", true},
		{"system.*", "system.uptime", true},
		{"system.*", "vm.memory.size", false},
		{"vfs.fs.size[*]", "vfs.fs.size[/,free]", true},
		{"proc.num", "proc.num", true},
		{"proc.num", "proc.num[nginx]", false},
	}
	for _, c := range cases {
		if got := MatchKey(c.pattern, c.key); got != c.want {
			t.Errorf("MatchKey(%q, %q) = %v, want %v", c.pattern, c.key, got, c.want)
		}
	}
}

type fakePlugin struct {
	keys []string
	fn   func(key string, params []string) (string, error)
}

func (f *fakePlugin) Keys() []string { return f.keys }
func (f *fakePlugin) Execute(ctx context.Context, key string, params []string) (string, error) {
	return f.fn(key, params)
}

func TestRegistryDispatch(t *testing.T) {
	reg := NewRegistry(&fakePlugin{
		keys: []string{"test.key"},
		fn: func(key string, params []string) (string, error) {
			return "ok:" + params[0], nil
		},
	})

	got, err := reg.Execute(t.Context(), "test.key[value]")
	if err != nil {
		t.Fatal(err)
	}
	if got != "ok:value" {
		t.Fatalf("got %q, want ok:value", got)
	}

	if _, err := reg.Execute(t.Context(), "unknown.key"); err != ErrUnsupported {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestCPUUtil(t *testing.T) {
	get := newCPUUtil(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	value, err := get(ctx)
	if err != nil || value < 0 || value > 100 {
		t.Fatalf("util=%v err=%v", value, err)
	}
}
