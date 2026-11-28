package plugin

import (
	"errors"
	"strings"
)

// ErrUnsupported возвращается, когда ни один плагин не обрабатывает ключ.
var ErrUnsupported = errors.New("unsupported item key")

// Plugin собирает значения для набора ключей элементов данных.
type Plugin interface {
	// Keys возвращает поддерживаемые ключи элементов данных (без параметров), например "system.uptime".
	Keys() []string
	// Execute возвращает значение для key с заданными параметрами.
	Execute(key string, params []string) (string, error)
}

// Registry направляет ключи элементов данных зарегистрированным плагинам.
type Registry struct {
	plugins []Plugin
}

func NewRegistry(plugins ...Plugin) *Registry {
	return &Registry{plugins: plugins}
}

func (r *Registry) Register(p Plugin) {
	r.plugins = append(r.plugins, p)
}

// Execute разбирает ключ и передаёт его подходящему плагину.
func (r *Registry) Execute(key string) (string, error) {
	name, params := ParseKey(key)
	for _, p := range r.plugins {
		for _, k := range p.Keys() {
			if k == name {
				return p.Execute(name, params)
			}
		}
	}
	return "", ErrUnsupported
}

// ParseKey разбивает ключ элемента данных на имя и параметры.
// Например: "system.cpu.load[all,avg1]" -> ("system.cpu.load", ["all", "avg1"]).
func ParseKey(key string) (string, []string) {
	open := strings.IndexByte(key, '[')
	if open < 0 || !strings.HasSuffix(key, "]") {
		return key, nil
	}
	name := key[:open]
	raw := key[open+1 : len(key)-1]
	if raw == "" {
		return name, nil
	}
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return name, parts
}

// MatchKey сообщает, соответствует ли key шаблону pattern, где '*' — подстановочный знак.
func MatchKey(pattern, key string) bool {
	if pattern == "" {
		return false
	}
	return wildcardMatch(pattern, key)
}

func wildcardMatch(pattern, s string) bool {
	// Итеративное сопоставление с поддержкой '*'.
	var p, st, mark int
	for i := 0; i < len(s); {
		if p < len(pattern) && (pattern[p] == '?' || pattern[p] == s[i]) {
			p++
			i++
			continue
		}
		if p < len(pattern) && pattern[p] == '*' {
			st = p
			mark = i
			p++
			continue
		}
		if st < len(pattern) {
			mark++
			i = mark
			p = st + 1
			continue
		}
		return false
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
