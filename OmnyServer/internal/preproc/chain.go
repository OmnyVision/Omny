package preproc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// Типы шагов предобработки (нумерация Omny, совместимая с Zabbix-кодированием).
const (
	StepMultiplier     = 0
	StepJSONPath       = 1
	StepXMLXPath       = 2
	StepTrim           = 3
	StepRegex          = 4
	StepDelta          = 5
	StepDeltaPerSecond = 6
	StepJavaScript     = 7
	StepPrometheus     = 8
	StepThrottling     = 9
	StepValidation     = 10
	StepFallback       = 11
)

// Step — один шаг предобработки. Params использует строковое кодирование Zabbix:
// для regex это "pattern\nreplacement", для multiplier — десятичный множитель.
type Step struct {
	Type   int    `json:"type"`
	Params string `json:"params"`
}

// Chain — упорядоченная последовательность шагов предобработки.
type Chain []Step

// ErrDrop — сигнал отбросить значение без сохранения (используется throttling).
var ErrDrop = errors.New("preprocessing: value dropped")

// StepError классифицирует ошибку конкретного шага предобработки.
type StepError struct {
	StepType int
	Err      error
}

func (e *StepError) Error() string {
	return fmt.Sprintf("preprocessing step %d: %v", e.StepType, e.Err)
}
func (e *StepError) Unwrap() error { return e.Err }

// StateStore — доступ к персистентному состоянию stateful-шагов.
// Реализуется store.Postgres; состояние переживает рестарт и реплики.
type StateStore interface {
	GetPreprocessingState(ctx context.Context, itemID uint64, key string) (model.PreprocessingState, error)
	SetPreprocessingState(ctx context.Context, itemID uint64, key string, s model.PreprocessingState) error
}

// Apply применяет цепочку без состояния (обратная совместимость для stateless-шагов).
func (c Chain) Apply(value string) (string, error) {
	return c.ApplyContext(context.Background(), 0, nil, value, time.Now().Unix())
}

func (s Step) stateKey() string {
	switch s.Type {
	case StepDelta:
		return "delta"
	case StepDeltaPerSecond:
		return "delta_per_second"
	case StepThrottling:
		return "throttling"
	default:
		return ""
	}
}

// ApplyContext применяет цепочку с доступом к персистентному состоянию.
// ts — текущее время (секунды эпохи), используется stateful-шагами.
func (c Chain) ApplyContext(ctx context.Context, itemID uint64, st StateStore, value string, ts int64) (string, error) {
	// Keep single-step keys compatible with persisted baselines. When a
	// type repeats, even its first occurrence must ignore the old shared key.
	counts := make(map[int]int)
	for _, s := range c {
		if s.stateKey() != "" {
			counts[s.Type]++
		}
	}
	var err error
	failed := false
	for position, s := range c {
		if s.Type == StepFallback {
			// fallback перехватывает ошибку предыдущего шага и подставляет значение по умолчанию.
			if failed {
				value = s.Params
				failed = false
				err = nil
			}
			continue
		}
		if failed {
			// после ошибки пропускаем шаги до fallback.
			continue
		}
		key := s.stateKey()
		if counts[s.Type] > 1 {
			key += ":" + strconv.Itoa(position)
		}
		value, err = applyStep(ctx, itemID, st, s, key, value, ts)
		if err != nil {
			failed = true
			value = ""
		}
	}
	if failed {
		return "", err
	}
	return value, nil
}

// zabbixReplacementToGo преобразует обратные ссылки в стиле Zabbix (\1..\9)
// в синтаксис замены regexp в Go ($1..$9).
func zabbixReplacementToGo(repl string) string {
	var b strings.Builder
	for i := 0; i < len(repl); i++ {
		if repl[i] == '\\' && i+1 < len(repl) && repl[i+1] >= '1' && repl[i+1] <= '9' {
			b.WriteByte('$')
			i++
			b.WriteByte(repl[i])
		} else {
			b.WriteByte(repl[i])
		}
	}
	return b.String()
}

func applyStep(ctx context.Context, itemID uint64, st StateStore, s Step, key, value string, ts int64) (string, error) {
	switch s.Type {
	case StepMultiplier:
		factor, err := strconv.ParseFloat(strings.TrimSpace(s.Params), 64)
		if err != nil {
			return "", &StepError{s.Type, fmt.Errorf("multiplier param: %w", err)}
		}
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", &StepError{s.Type, fmt.Errorf("multiplier value: %w", err)}
		}
		return strconv.FormatFloat(f*factor, 'f', -1, 64), nil

	case StepJSONPath:
		out, err := jsonPathExtract(s.Params, value)
		if err != nil {
			return "", &StepError{s.Type, err}
		}
		return out, nil

	case StepXMLXPath:
		out, err := xmlXPathExtract(s.Params, value)
		if err != nil {
			return "", &StepError{s.Type, err}
		}
		return out, nil

	case StepTrim:
		return strings.TrimSpace(value), nil

	case StepRegex:
		pattern, replacement, _ := strings.Cut(s.Params, "\n")
		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", &StepError{s.Type, fmt.Errorf("regex param: %w", err)}
		}
		return re.ReplaceAllString(value, zabbixReplacementToGo(replacement)), nil

	case StepDelta, StepDeltaPerSecond:
		return applyDelta(ctx, itemID, st, s, key, value, ts)

	case StepJavaScript:
		out, err := runJavaScript(s.Params, value)
		if err != nil {
			return "", &StepError{s.Type, err}
		}
		return out, nil

	case StepPrometheus:
		out, err := prometheusExtract(s.Params, value)
		if err != nil {
			return "", &StepError{s.Type, err}
		}
		return out, nil

	case StepThrottling:
		return applyThrottling(ctx, itemID, st, s, key, value, ts)

	case StepValidation:
		return validate(s.Params, value)

	case StepFallback:
		// Обрабатывается в ApplyContext; здесь — passthrough.
		return value, nil

	default:
		// Неизвестные шаги пропускают значение без изменений.
		return value, nil
	}
}

func statefulErr(t int) error {
	return &StepError{StepType: t, Err: errors.New("stateful step requires state store")}
}

var errNonFinite = errors.New("non-finite counter")

// Keep integer operands exact until subtraction, including the zero baseline.
type counterNumber struct {
	integer  int64
	decimal  float64
	floating bool
}

func parseCounter(raw string) (counterNumber, error) {
	raw = strings.TrimSpace(raw)
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return counterNumber{integer: n}, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return counterNumber{}, fmt.Errorf("counter: %w", err)
	}
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return counterNumber{}, errNonFinite
	}
	return counterNumber{decimal: f, floating: true}, nil
}

func (n counterNumber) asFloat() float64 {
	if n.floating {
		return n.decimal
	}
	return float64(n.integer)
}

func (n counterNumber) delta(previous counterNumber, seconds uint64) (string, error) {
	if !n.floating && !previous.floating {
		// The difference between two signed bigint values may need an extra bit.
		diff := new(big.Int).Sub(big.NewInt(n.integer), big.NewInt(previous.integer))
		if seconds == 1 {
			return diff.String(), nil
		}
		rate := new(big.Rat).SetFrac(diff, new(big.Int).SetUint64(seconds))
		if rate.IsInt() {
			return rate.Num().String(), nil
		}
		f, _ := rate.Float64()
		return strconv.FormatFloat(f, 'f', -1, 64), nil
	}
	result := (n.asFloat() - previous.asFloat()) / float64(seconds)
	if math.IsInf(result, 0) || math.IsNaN(result) {
		return "", errNonFinite
	}
	return strconv.FormatFloat(result, 'f', -1, 64), nil
}

func applyDelta(ctx context.Context, itemID uint64, st StateStore, s Step, key, value string, ts int64) (string, error) {
	if st == nil {
		return "", statefulErr(s.Type)
	}
	current, err := parseCounter(value)
	if err != nil {
		return "", &StepError{s.Type, err}
	}
	state, err := st.GetPreprocessingState(ctx, itemID, key)
	if err != nil {
		return "", &StepError{s.Type, err}
	}
	var previous counterNumber
	if state.LastValue != "" {
		previous, err = parseCounter(state.LastValue)
		if errors.Is(err, errNonFinite) {
			// Older versions could persist NaN or infinity as a rate baseline.
			state.LastValue = ""
		} else if err != nil {
			return "", &StepError{s.Type, err}
		}
	}
	result := "0"
	if s.Type == StepDelta || (state.LastValue != "" && ts > state.LastTimestamp) {
		seconds := uint64(1)
		if s.Type == StepDeltaPerSecond {
			seconds = uint64(ts) - uint64(state.LastTimestamp)
		}
		result, err = current.delta(previous, seconds)
		if err != nil {
			return "", &StepError{s.Type, err}
		}
	}
	if err := st.SetPreprocessingState(ctx, itemID, key, model.PreprocessingState{LastValue: value, LastTimestamp: ts, HasTimestamp: true}); err != nil {
		return "", &StepError{s.Type, err}
	}
	return result, nil
}

// applyThrottling подавляет значения, приходящие чаще заданного интервала (stateful).
func applyThrottling(ctx context.Context, itemID uint64, st StateStore, s Step, key, value string, ts int64) (string, error) {
	if st == nil {
		return "", statefulErr(s.Type)
	}
	interval, err := strconv.ParseInt(strings.TrimSpace(s.Params), 10, 64)
	if err != nil || interval <= 0 {
		return "", &StepError{s.Type, fmt.Errorf("throttling param: %w", err)}
	}
	state, err := st.GetPreprocessingState(ctx, itemID, key)
	if err != nil {
		return "", &StepError{s.Type, err}
	}
	if state.HasTimestamp && ts-state.LastTimestamp < interval {
		return "", ErrDrop
	}
	if err := st.SetPreprocessingState(ctx, itemID, key, model.PreprocessingState{HasTimestamp: true, LastTimestamp: ts}); err != nil {
		return "", &StepError{s.Type, err}
	}
	return value, nil
}

// validate проверяет значение на соответствие диапазону или регулярному выражению.
func validate(params, value string) (string, error) {
	switch {
	case strings.HasPrefix(params, "range:"):
		parts := strings.Split(strings.TrimPrefix(params, "range:"), ":")
		if len(parts) != 2 {
			return "", &StepError{StepValidation, fmt.Errorf("invalid range param %q", params)}
		}
		min, err1 := strconv.ParseFloat(parts[0], 64)
		max, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 != nil || err2 != nil {
			return "", &StepError{StepValidation, fmt.Errorf("invalid range bounds %q", params)}
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return "", &StepError{StepValidation, fmt.Errorf("value not numeric: %w", err)}
		}
		if v < min || v > max {
			return "", &StepError{StepValidation, fmt.Errorf("value %v out of range [%v, %v]", v, min, max)}
		}
		return value, nil

	case strings.HasPrefix(params, "regex:"):
		pattern := strings.TrimPrefix(params, "regex:")
		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", &StepError{StepValidation, fmt.Errorf("invalid regex %q: %w", pattern, err)}
		}
		if !re.MatchString(value) {
			return "", &StepError{StepValidation, fmt.Errorf("value does not match %q", pattern)}
		}
		return value, nil

	default:
		return "", &StepError{StepValidation, fmt.Errorf("unknown validation param %q", params)}
	}
}
