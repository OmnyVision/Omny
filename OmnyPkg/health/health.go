// Package health предоставляет единый liveness/readiness-реестр зависимостей.
package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// Checker — проверка готовности одной зависимости.
type Checker interface {
	Name() string
	Check(ctx context.Context) error
}

// CheckFunc — функциональный адаптер Checker с заданным именем.
type CheckFunc struct {
	name string
	fn   func(ctx context.Context) error
}

func (c CheckFunc) Name() string { return c.name }

func (c CheckFunc) Check(ctx context.Context) error { return c.fn(ctx) }

// NewCheck создаёт Checker из имени и функции.
func NewCheck(name string, fn func(ctx context.Context) error) Checker {
	return CheckFunc{name: name, fn: fn}
}

// Registry хранит зарегистрированные проверки готовности.
type Registry struct {
	mu       sync.RWMutex
	checkers []dependency
}

// Проверка зависимости с одним слотом для выполняющейся операции.
type dependency struct {
	checker Checker
	slot    chan struct{}
}

// Запуск проверки в пределах бюджета вызывающего и зависимости.
func (d dependency) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	select {
	case d.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := budgetError(ctx); err != nil {
		<-d.slot
		return err
	}

	done := make(chan error, 1)
	go func() {
		err := runCheck(ctx, d.checker)
		<-d.slot
		done <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		if budgetErr := budgetError(ctx); budgetErr != nil {
			return budgetErr
		}
		return err
	}
}

// Проверка абсолютного срока, включая момент до срабатывания таймера контекста.
func budgetError(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return ctx.Err()
}

// Преобразование паники проверки в отказ зависимости.
func runCheck(ctx context.Context, checker Checker) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("checker panic")
		}
	}()
	return checker.Check(ctx)
}

// Создание пустого реестра зависимостей.
func New() *Registry {
	return &Registry{}
}

// Register добавляет проверку.
func (r *Registry) Register(c Checker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkers = append(r.checkers, dependency{checker: c, slot: make(chan struct{}, 1)})
}

// Ready выполняет все проверки и возвращает карту ошибок (пустая — готов).
func (r *Registry) Ready(ctx context.Context) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	r.mu.RLock()
	checkers := append([]dependency(nil), r.checkers...)
	r.mu.RUnlock()

	failures := make(map[string]string)
	for _, c := range checkers {
		started := time.Now()
		if err := c.check(ctx); err != nil {
			code := "unavailable"
			var networkError net.Error
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
				(errors.As(err, &networkError) && networkError.Timeout()) {
				code = "timeout"
			}
			name := c.checker.Name()
			failures[name] = code
			slog.Warn("readiness check failed", "check", name, "reason", code,
				"duration", time.Since(started), "error_type", fmt.Sprintf("%T", err))
		}
	}
	return failures
}

// HealthHandler — liveness: процесс жив.
func (r *Registry) HealthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// ReadyHandler — readiness: все зависимости готовы, иначе 503.
func (r *Registry) ReadyHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		failures := r.Ready(req.Context())
		if len(failures) == 0 {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "unavailable",
			"checks": failures,
		})
	}
}

// Handler возвращает http.Handler с маршрутами /healthz и /readyz.
func (r *Registry) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", r.HealthHandler())
	mux.HandleFunc("/readyz", r.ReadyHandler())
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
