package preproc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"omny.dev/server/internal/model"
)

// memStateStore — in-memory реализация StateStore для тестов.
type memStateStore struct {
	mu sync.Mutex
	m  map[string]model.PreprocessingState
}

func newMemStateStore() *memStateStore {
	return &memStateStore{m: map[string]model.PreprocessingState{}}
}

func (s *memStateStore) key(itemID uint64, k string) string {
	return fmt.Sprintf("%d:%s", itemID, k)
}

func (s *memStateStore) GetPreprocessingState(_ context.Context, itemID uint64, key string) (model.PreprocessingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[s.key(itemID, key)], nil
}

func (s *memStateStore) SetPreprocessingState(_ context.Context, itemID uint64, key string, st model.PreprocessingState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[s.key(itemID, key)] = st
	return nil
}

func TestJSONPath(t *testing.T) {
	c := Chain{{Type: StepJSONPath, Params: "$.data.cpu"}}
	out, err := c.Apply(`{"data":{"cpu":42.5}}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "42.5" {
		t.Fatalf("got %q, want 42.5", out)
	}
}

func TestXMLXPath(t *testing.T) {
	c := Chain{{Type: StepXMLXPath, Params: "//cpu"}}
	out, err := c.Apply(`<root><cpu>42.5</cpu></root>`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "42.5" {
		t.Fatalf("got %q, want 42.5", out)
	}
}

func TestDelta(t *testing.T) {
	st := newMemStateStore()
	c := Chain{{Type: StepDelta, Params: "1"}}
	out, err := c.ApplyContext(context.Background(), 1, st, "100", 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "100" {
		t.Fatalf("first got %q, want 100", out)
	}
	out, err = c.ApplyContext(context.Background(), 1, st, "150", 1)
	if err != nil {
		t.Fatal(err)
	}
	if out != "50" {
		t.Fatalf("second got %q, want 50", out)
	}
}

func TestDeltaPerSecond(t *testing.T) {
	st := newMemStateStore()
	c := Chain{{Type: StepDeltaPerSecond, Params: "1"}}
	out, err := c.ApplyContext(context.Background(), 1, st, "1000", 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "0" {
		t.Fatalf("first got %q, want 0", out)
	}
	out, err = c.ApplyContext(context.Background(), 1, st, "1100", 10)
	if err != nil {
		t.Fatal(err)
	}
	if out != "10" {
		t.Fatalf("second got %q, want 10", out)
	}
}

func TestThrottling(t *testing.T) {
	for _, tc := range []struct{ name, value string }{{"number", "1"}, {"empty", ""}, {"decoded NUL", "a\x00b"}} {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStateStore()
			c := Chain{{Type: StepThrottling, Params: "60"}}
			out, err := c.ApplyContext(t.Context(), 1, st, tc.value, 0)
			if err != nil || out != tc.value {
				t.Fatalf("first: %q, %v", out, err)
			}
			state, err := st.GetPreprocessingState(t.Context(), 1, "throttling")
			if err != nil || state.LastValue != "" || !state.HasTimestamp {
				t.Fatalf("expected timestamp only, got %+v, %v", state, err)
			}
			if _, err := c.ApplyContext(t.Context(), 1, st, "2", 10); !errors.Is(err, ErrDrop) {
				t.Fatalf("second got err %v, want ErrDrop", err)
			}
		})
	}
}

func TestValidationRange(t *testing.T) {
	c := Chain{{Type: StepValidation, Params: "range:0:100"}}
	if _, err := c.Apply("150"); err == nil {
		t.Fatal("expected error for out-of-range value")
	}
	if out, err := c.Apply("50"); err != nil || out != "50" {
		t.Fatalf("in-range got %q, %v", out, err)
	}
}

func TestFallback(t *testing.T) {
	c := Chain{
		{Type: StepValidation, Params: "range:0:100"},
		{Type: StepFallback, Params: "0"},
	}
	out, err := c.Apply("150")
	if err != nil {
		t.Fatal(err)
	}
	if out != "0" {
		t.Fatalf("got %q, want 0", out)
	}
}

func TestJavaScript(t *testing.T) {
	c := Chain{{Type: StepJavaScript, Params: "return value * 2;"}}
	out, err := c.Apply("5")
	if err != nil {
		t.Fatal(err)
	}
	if out != "10" {
		t.Fatalf("got %q, want 10", out)
	}
}

func TestPrometheus(t *testing.T) {
	c := Chain{{Type: StepPrometheus, Params: "node_cpu_seconds_total"}}
	out, err := c.Apply(`node_cpu_seconds_total{cpu="0",mode="idle"} 42.5`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "42.5" {
		t.Fatalf("got %q, want 42.5", out)
	}
}

// Negative: злонамеренный JS (бесконечный цикл) должен прерываться по таймауту.
func TestJavaScriptTimeout(t *testing.T) {
	c := Chain{{Type: StepJavaScript, Params: "while(true){}"}}
	if _, err := c.Apply("x"); err == nil {
		t.Fatal("expected timeout error for infinite loop")
	}
}

// Negative: доступ к require/fs запрещён в sandbox.
func TestJavaScriptNoRequire(t *testing.T) {
	c := Chain{{Type: StepJavaScript, Params: "return require('fs');"}}
	if _, err := c.Apply("x"); err == nil {
		t.Fatal("expected error for require access")
	}
}

// Negative: слишком большой вход для JS-шага отклоняется.
func TestJavaScriptOversizedInput(t *testing.T) {
	c := Chain{{Type: StepJavaScript, Params: "return value;"}}
	big := strings.Repeat("a", maxJSInput+1)
	if _, err := c.Apply(big); err == nil {
		t.Fatal("expected error for oversized input")
	}
}

// Negative: несуществующий JSONPath возвращает ошибку.
func TestJSONPathNoMatch(t *testing.T) {
	c := Chain{{Type: StepJSONPath, Params: "$.missing"}}
	if _, err := c.Apply(`{"data":{}}`); err == nil {
		t.Fatal("expected error for missing jsonpath")
	}
}

// Stateful-шаг переживает «рестарт»: новое состояние читается из того же store.
func TestDeltaPersistsAcrossRestart(t *testing.T) {
	st := newMemStateStore()
	c1 := Chain{{Type: StepDelta, Params: "1"}}
	if out, err := c1.ApplyContext(context.Background(), 1, st, "100", 0); err != nil || out != "100" {
		t.Fatalf("first got %q, %v", out, err)
	}
	// «Рестарт»: новый Chain, тот же персистентный store.
	c2 := Chain{{Type: StepDelta, Params: "1"}}
	out, err := c2.ApplyContext(context.Background(), 1, st, "150", 1)
	if err != nil {
		t.Fatal(err)
	}
	if out != "50" {
		t.Fatalf("after restart got %q, want 50", out)
	}
}

func TestDeltaPrecision(t *testing.T) {
	for _, tc := range []struct {
		name, prev, cur, want string
		step                  int
		elapsed               int64
	}{
		{"fraction", "1.75", "1.25", "-0.5", StepDelta, 1},
		{"negative overflow", "9223372036854775807", "-9223372036854775808", "-18446744073709551615", StepDelta, 1},
		{"positive overflow", "-9223372036854775808", "9223372036854775807", "18446744073709551615", StepDelta, 1},
		{"rate", "9007199254740992", "9007199254740993", "0.5", StepDeltaPerSecond, 2},
		{"integer rate", "0", "9223372036854775807", "9223372036854775807", StepDeltaPerSecond, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newMemStateStore()
			chain := Chain{{Type: tc.step}}
			if _, err := chain.ApplyContext(t.Context(), 1, st, tc.prev, 0); err != nil {
				t.Fatal(err)
			}
			if got, err := chain.ApplyContext(t.Context(), 1, st, tc.cur, tc.elapsed); err != nil || got != tc.want {
				t.Fatalf("got %q, %v want %q", got, err, tc.want)
			}
		})
	}
}

func TestDeltaNonFinite(t *testing.T) {
	for _, step := range []int{StepDelta, StepDeltaPerSecond} {
		rule := Step{Type: step}
		t.Run(rule.stateKey(), func(t *testing.T) {
			st := newMemStateStore()
			chain := Chain{rule, {Type: StepFallback, Params: "7"}}
			for _, v := range []string{"NaN", "+Inf", "-Inf", "Infinity", "nan"} {
				if got, err := chain.ApplyContext(t.Context(), 1, st, v, 0); err != nil || got != "7" {
					t.Fatalf("fallback for %s: %q, %v", v, got, err)
				}
			}
			if len(st.m) != 0 {
				t.Fatal("invalid baseline saved")
			}
			if _, err := chain.ApplyContext(t.Context(), 1, st, "100", 1); err != nil {
				t.Fatal(err)
			}
			if got, err := chain.ApplyContext(t.Context(), 1, st, "-Inf", 1); err != nil || got != "7" {
				t.Fatal(got, err)
			}
			if got, err := chain.ApplyContext(t.Context(), 1, st, "105", 2); err != nil || got != "5" {
				t.Fatal(got, err)
			}
		})
	}
}
