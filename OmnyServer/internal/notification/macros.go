// Package notification реализует каналы доставки уведомлений и макросы сообщений.
package notification

import (
	"regexp"
	"strings"
)

var macroRe = regexp.MustCompile(`\{[^{}]+\}`)

// Known macro names.
const (
	MacroHostName    = "HOST.NAME"
	MacroItemValue   = "ITEM.VALUE"
	MacroTriggerName = "TRIGGER.NAME"
	MacroEventID     = "EVENT.ID"
	MacroProblemURL  = "PROBLEM.URL"
)

// ExpandMacros заменяет макросы вида {KEY} значениями из vars. Неизвестные макросы
// остаются без изменений, чтобы не терять информацию в шаблоне.
func ExpandMacros(template string, vars map[string]string) string {
	return macroRe.ReplaceAllStringFunc(template, func(m string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(m, "{"), "}")
		if v, ok := vars[key]; ok {
			return v
		}
		if v, ok := vars[m]; ok {
			return v
		}
		return m
	})
}
