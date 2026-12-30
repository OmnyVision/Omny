package plugin

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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
	byKey            map[string]registeredPlugin
	errors, timeouts atomic.Uint64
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

// Register snapshots static keys before serving requests. The first registration
// wins each key and all keys of one registration share the same slots.
func (r *Registry) Register(p Plugin) {
	if r.byKey == nil {
		r.byKey = make(map[string]registeredPlugin)
	}
	entry := registeredPlugin{p, make(chan struct{}, 8)}
	for _, key := range p.Keys() {
		if _, exists := r.byKey[key]; !exists {
			r.byKey[key] = entry
		}
	}
}

// Call publishes its result by closing done only after the plugin releases its slot.
type Call struct {
	registry *Registry
	once     sync.Once
	done     chan struct{}
	value    string
	err      error
}

func (c *Call) Done() <-chan struct{} { return c.done }

func (c *Call) Wait(ctx context.Context) (value string, err error) {
	defer c.once.Do(func() {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			c.registry.timeouts.Add(1)
		case err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrNoData):
			c.registry.errors.Add(1)
		}
	})
	select {
	case <-c.done:
		return c.value, c.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (r *Registry) Execute(ctx context.Context, key string) (string, error) {
	call, err := r.start(ctx, key, true)
	if err != nil {
		return "", err
	}
	return call.Wait(ctx)
}

// TryStart returns (nil, nil) when all slots of the matching plugin are busy.
func (r *Registry) TryStart(ctx context.Context, key string) (*Call, error) {
	return r.start(ctx, key, false)
}

func (r *Registry) start(ctx context.Context, key string, wait bool) (*Call, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, params := ParseKey(key)
	p, ok := r.byKey[name]
	if !ok {
		return nil, ErrUnsupported
	}
	if _, diagnostic := p.Plugin.(*Diagnostics); diagnostic && key != name {
		return nil, ErrUnsupported
	}
	return p.start(ctx, r, name, params, wait)
}

func (p registeredPlugin) start(ctx context.Context, r *Registry, key string, params []string, wait bool) (*Call, error) {
	if wait {
		select {
		case p.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		select {
		case p.slots <- struct{}{}:
		default:
			return nil, nil
		}
	}
	c := &Call{registry: r, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		defer func() { <-p.slots }()
		if c.err = ctx.Err(); c.err == nil {
			c.value, c.err = p.Execute(ctx, key, params)
		}
	}()
	return c, nil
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
