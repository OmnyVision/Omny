package template

import "testing"

func TestExpand(t *testing.T) {
	m := map[string]string{
		"{$HOST}": "web-01",
		"{$PORT}": "8080",
	}

	cases := []struct {
		in   string
		want string
	}{
		{"{$HOST}:{$PORT}", "web-01:8080"},
		{"key[{$HOST}]", "key[web-01]"},
		{"{$UNKNOWN}", "{$UNKNOWN}"},
		{"no macros", "no macros"},
	}

	for _, tc := range cases {
		if got := Expand(tc.in, m); got != tc.want {
			t.Errorf("Expand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExpandInnerKey(t *testing.T) {
	// Ключи без фигурных скобок тоже поддерживаются.
	m := map[string]string{"HOST": "web-01"}
	if got := Expand("{$HOST}", m); got != "web-01" {
		t.Errorf("Expand = %q, want web-01", got)
	}
}
