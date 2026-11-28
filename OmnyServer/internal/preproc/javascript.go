package preproc

import (
	"fmt"
	"time"

	"github.com/dop251/goja"
)

const (
	jsTimeout  = 100 * time.Millisecond
	maxJSInput = 1 << 20 // 1 MiB
	maxJSCode  = 1 << 16 // 64 KiB
)

// runJavaScript выполняет JS-шаг в изолированном sandbox (goja).
// Доступны только стандартные объекты ECMAScript (Math, JSON, String, Number);
// динамическое выполнение кода (eval/Function) и Node.js-глобалы запрещены.
func runJavaScript(code, value string) (string, error) {
	if len(value) > maxJSInput {
		return "", fmt.Errorf("javascript: input too large (%d bytes)", len(value))
	}
	if len(code) > maxJSCode {
		return "", fmt.Errorf("javascript: code too large (%d bytes)", len(code))
	}

	vm := goja.New()
	// Запрещаем динамическое выполнение кода и потенциально опасные глобалы.
	for _, g := range []string{
		"eval", "Function", "require", "process", "global", "globalThis",
		"setTimeout", "setInterval", "setImmediate", "fetch",
		"XMLHttpRequest", "WebSocket", "Buffer",
	} {
		_ = vm.Set(g, goja.Undefined())
	}
	_ = vm.Set("value", value)

	// Код — тело функции (как в Zabbix): оборачиваем в IIFE, чтобы `return` был валиден.
	wrapped := "(function() {\n" + code + "\n})()"

	// Таймаут: прерываем выполнение через jsTimeout.
	done := make(chan struct{})
	go func() {
		select {
		case <-time.After(jsTimeout):
			vm.Interrupt("timeout")
		case <-done:
		}
	}()
	res, err := vm.RunString(wrapped)
	close(done)
	if err != nil {
		return "", fmt.Errorf("javascript: %w", err)
	}
	return jsToString(res), nil
}

func jsToString(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	return v.String()
}
