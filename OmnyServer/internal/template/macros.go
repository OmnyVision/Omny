// Package template реализует наследование шаблонов, макросы и effective config.
package template

import (
	"regexp"
	"strings"
)

var macroRe = regexp.MustCompile(`\{\$[^{}]+\}`)

// Expand заменяет макросы {$NAME} значениями из m. Ключи могут быть как полным
// видом `{$NAME}`, так и внутренним именем `NAME`. Неизвестные макросы остаются
// без изменений.
func Expand(s string, m map[string]string) string {
	return macroRe.ReplaceAllStringFunc(s, func(match string) string {
		if v, ok := m[match]; ok {
			return v
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(match, "{$"), "}")
		if v, ok := m[inner]; ok {
			return v
		}
		return match
	})
}
