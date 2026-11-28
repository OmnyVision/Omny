package notification

import (
	"context"
	"testing"
)

func TestValidateWebhookURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool // true = ok, false = error
	}{
		{"http://127.0.0.1/hook", false},
		{"http://localhost/hook", false},
		{"http://10.0.0.1/hook", false},
		{"http://192.168.1.1/hook", false},
		{"http://169.254.1.1/hook", false},
		{"http://8.8.8.8/hook", true},
		{"ftp://8.8.8.8/hook", false},
	}
	for _, tc := range cases {
		err := validateWebhookURL(tc.url)
		if tc.want && err != nil {
			t.Errorf("validateWebhookURL(%q) unexpected error: %v", tc.url, err)
		}
		if !tc.want && err == nil {
			t.Errorf("validateWebhookURL(%q) expected error, got nil", tc.url)
		}
	}
}

func TestScriptAllowlist(t *testing.T) {
	s, err := newScriptSender(map[string]any{
		"command":   "/usr/local/bin/notify.sh",
		"enabled":   true,
		"allowlist": []any{"/usr/local/bin/notify.sh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Команда в allowlist, но скрипт не существует — ошибка будет от exec, а не от allowlist.
	_ = s.Send(context.Background(), Message{Subject: "s", Body: "b"})

	// Команда вне allowlist — должна быть отклонена до exec.
	s2, err := newScriptSender(map[string]any{
		"command":   "/bin/rm",
		"enabled":   true,
		"allowlist": []any{"/usr/local/bin/notify.sh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s2.Send(context.Background(), Message{})
	if err == nil || err.Error() != "script command not in allowlist" {
		t.Fatalf("expected allowlist rejection, got %v", err)
	}
}
