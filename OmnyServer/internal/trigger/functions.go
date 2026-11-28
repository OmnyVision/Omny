package trigger

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type HistoryPoint struct {
	Clock int64
	Value float64
}

// ApplyFunction вычисляет триггерную функцию по временному ряду.
func ApplyFunction(fn string, params []string, values []HistoryPoint) (float64, error) {
	switch fn {
	case "last":
		if len(values) == 0 {
			return 0, fmt.Errorf("no data")
		}
		return values[len(values)-1].Value, nil

	case "min", "max", "avg", "sum":
		w := window(params, values)
		if len(w) == 0 {
			return 0, fmt.Errorf("no data")
		}
		switch fn {
		case "min":
			m := w[0].Value
			for _, v := range w[1:] {
				if v.Value < m {
					m = v.Value
				}
			}
			return m, nil
		case "max":
			m := w[0].Value
			for _, v := range w[1:] {
				if v.Value > m {
					m = v.Value
				}
			}
			return m, nil
		case "avg":
			sum := 0.0
			for _, v := range w {
				sum += v.Value
			}
			return sum / float64(len(w)), nil
		case "sum":
			sum := 0.0
			for _, v := range w {
				sum += v.Value
			}
			return sum, nil
		}

	case "count":
		return float64(len(values)), nil

	case "nodata":
		if len(values) == 0 {
			return 1, nil
		}
		return 0, nil

	case "change":
		if len(values) < 2 {
			return 0, nil
		}
		return values[len(values)-1].Value - values[len(values)-2].Value, nil

	case "diff":
		if len(values) < 2 {
			return 0, nil
		}
		return math.Abs(values[len(values)-1].Value - values[len(values)-2].Value), nil
	}

	return 0, fmt.Errorf("unsupported function %q", fn)
}

// window выбирает окно временного ряда на основе параметров функции.
// Поддерживает "#N" (последние N значений); прочие параметры (периоды времени) используют все значения.
func window(params []string, values []HistoryPoint) []HistoryPoint {
	if len(params) > 0 && strings.HasPrefix(params[0], "#") {
		n, err := strconv.Atoi(params[0][1:])
		if err == nil && n > 0 && n < len(values) {
			return values[len(values)-n:]
		}
	}
	return values
}
