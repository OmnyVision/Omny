package notification

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ScriptSender запускает внешний скрипт. Опасные remote commands выключены по
// умолчанию и включаются только явным флагом enabled в конфигурации media type.
// Дополнительно команда должна входить в allowlist (если задан).
type ScriptSender struct {
	command   string
	enabled   bool
	allowlist []string
}

func newScriptSender(cfg map[string]any) (*ScriptSender, error) {
	command := strVal(cfg, "command")
	if command == "" {
		return nil, errors.New("script media type requires 'command'")
	}
	enabled := false
	if v, ok := cfg["enabled"].(bool); ok {
		enabled = v
	}
	var allowlist []string
	if v, ok := cfg["allowlist"].([]any); ok {
		for _, e := range v {
			if s, ok := e.(string); ok && s != "" {
				allowlist = append(allowlist, s)
			}
		}
	}
	return &ScriptSender{command: command, enabled: enabled, allowlist: allowlist}, nil
}

func (s *ScriptSender) Send(ctx context.Context, msg Message) error {
	if !s.enabled {
		return errors.New("script sender disabled")
	}
	parts := strings.Fields(s.command)
	if len(parts) == 0 {
		return errors.New("empty script command")
	}
	if len(s.allowlist) > 0 && !contains(s.allowlist, parts[0]) {
		return errors.New("script command not in allowlist")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)
	cmd.Env = append(os.Environ(),
		"OMNY_SUBJECT="+msg.Subject,
		"OMNY_BODY="+msg.Body,
		"OMNY_TO="+msg.To,
		"OMNY_MESSAGE_ID="+msg.ID,
	)
	return cmd.Run()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
