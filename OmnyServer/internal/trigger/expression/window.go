package expression

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var ErrNoData = errors.New("no numeric data")

type Window struct {
	Period time.Duration
	Limit  int64
}

func ParseWindow(fn string, params []string) (Window, error) {
	var w Window
	switch fn {
	case "last", "change", "diff":
		if len(params) != 0 {
			return w, fmt.Errorf("%s takes no arguments", fn)
		}
	case "min", "max", "avg", "sum", "count", "nodata":
	default:
		return w, fmt.Errorf("unknown trigger function %q", fn)
	}
	if len(params) == 0 {
		return w, nil
	}
	if len(params) != 1 || params[0] == "" {
		return w, fmt.Errorf("%s expects one positive period or sample count", fn)
	}
	raw := params[0]
	if strings.HasPrefix(raw, "#") {
		n, err := strconv.ParseUint(raw[1:], 10, 63)
		if fn == "nodata" || err != nil || n == 0 {
			return w, fmt.Errorf("invalid sample count for %s", fn)
		}
		w.Limit = int64(n)
		return w, nil
	}
	factor := time.Second
	switch raw[len(raw)-1] {
	case 's':
		raw = raw[:len(raw)-1]
	case 'm':
		factor = time.Minute
		raw = raw[:len(raw)-1]
	case 'h':
		factor = time.Hour
		raw = raw[:len(raw)-1]
	case 'd':
		factor = 24 * time.Hour
		raw = raw[:len(raw)-1]
	}
	n, err := strconv.ParseUint(raw, 10, 63)
	if err != nil || n == 0 || n > uint64((1<<63-1)/factor) {
		return w, fmt.Errorf("invalid %s period: expected positive seconds or s, m, h, d", fn)
	}
	w.Period = time.Duration(n) * factor
	return w, nil
}

// Event-only expressions keep the existing ingest/confirmation protocol.
func Scheduled(refs []FuncNode) bool {
	for _, r := range refs {
		switch r.Function {
		case "last", "change", "diff":
		default:
			return true
		}
	}
	return false
}
