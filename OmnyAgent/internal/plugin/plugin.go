package plugin

import (
	"context"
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
	Execute(ctx context.Context, key string, params []string) (string, error)
}

// Registry направляет ключи элементов данных зарегистрированным плагинам.
type Registry struct {
	plugins []registeredPlugin
}

type registeredPlugin struct {
	Plugin
	slots chan struct{}
}

// NewRegistry creates a registry with plugins in lookup order.
func NewRegistry(plugins ...Plugin) *Registry {
	r := &Registry{}
	for _, p := range plugins {
		r.Register(p)
	}
	return r
}

// Register adds a plugin after the existing plugins.
func (r *Registry) Register(p Plugin) {
	r.plugins = append(r.plugins, registeredPlugin{p, make(chan struct{}, 8)})
}

// Execute разбирает ключ и передаёт его подходящему плагину.
func (r *Registry) Execute(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	name, params := ParseKey(key)
	for _, p := range r.plugins {
		for _, k := range p.Keys() {
			if k == name {
				return p.run(ctx, name, params)
			}
		}
	}
	return "", ErrUnsupported
}

// A syscall can outlive its request. Keep the plugin slot until Execute actually returns.
func (p registeredPlugin) run(ctx context.Context, key string, params []string) (string, error) {
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-p.slots }()
		if ctx.Err() != nil {
			return
		}
		v, err := p.Execute(ctx, key, params)
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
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

// MatchKey сообщает, соответствует ли key шаблону pattern, где '*' заменяет любую последовательность байтов, а '?' — один байт.
func MatchKey(pattern, key string) bool {
	if pattern == "" {
		return false
	}
	return wildcardMatch(pattern, key)
}

func wildcardMatch(pattern, s string) bool {
	// Итеративное сопоставление с поддержкой '*'.
	var p, mark int
	lastStar := -1
	for i := 0; i < len(s); {
		if p < len(pattern) && (pattern[p] == '?' || (pattern[p] != '*' && pattern[p] == s[i])) {
			p++
			i++
			continue
		}
		if p < len(pattern) && pattern[p] == '*' {
			lastStar = p
			mark = i
			p++
			continue
		}
		if lastStar >= 0 {
			mark++
			i = mark
			p = lastStar + 1
			continue
		}
		return false
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
