package trigger

import (
	"fmt"
	"math"
	"time"

	"omny.dev/server/internal/trigger/expression"
)

type HistoryPoint struct {
	Clock int64
	NS    int64
	Value float64
}

// ApplyFunction вычисляет триггерную функцию по временному ряду.
func ApplyFunction(fn string, params []string, values []HistoryPoint) (float64, error) {
	return ApplyFunctionAt(fn, params, values, time.Now())
}

// ApplyFunctionAt expects points in chronological order. Without a parameter
// the caller supplies the complete legacy range.
func ApplyFunctionAt(fn string, params []string, values []HistoryPoint, at time.Time) (float64, error) {
	w, err := expression.ParseWindow(fn, params)
	if err != nil {
		return 0, err
	}
	if len(params) > 0 {
		for len(values) > 0 {
			v := values[len(values)-1]
			if !time.Unix(v.Clock, v.NS).After(at) {
				break
			}
			values = values[:len(values)-1]
		}
		if w.Limit > 0 && int64(len(values)) > w.Limit {
			values = values[int64(len(values))-w.Limit:]
		}
		if w.Period > 0 {
			from := at.Add(-w.Period)
			for len(values) > 0 && !time.Unix(values[0].Clock, values[0].NS).After(from) {
				values = values[1:]
			}
		}
	}
	switch fn {
	case "last":
		if len(values) == 0 {
			return 0, expression.ErrNoData
		}
		return values[len(values)-1].Value, nil

	case "min", "max", "avg", "sum":
		w := values
		if len(w) == 0 {
			return 0, expression.ErrNoData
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
