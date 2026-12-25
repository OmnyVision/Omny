package trigger

import (
	"errors"
	"testing"
	"time"

	"omny.dev/server/internal/trigger/expression"
)

func TestIS47Windows(t *testing.T) {
	at := time.Unix(10000, 500)
	for _, tc := range []struct {
		fn, arg string
		points  []HistoryPoint
		want    float64
	}{
		{"nodata", "5m", []HistoryPoint{{9400, 0, 100}}, 1},
		{"avg", "5m", []HistoryPoint{{9400, 0, 100}, {9990, 0, 0}}, 0},
		{"count", "5m", []HistoryPoint{{9400, 0, 100}, {9990, 0, 0}}, 1},
		{"sum", "300", []HistoryPoint{{9700, 499, 100}, {9700, 500, 40}, {9700, 501, 2}, {10000, 500, 1}, {10000, 501, 3}}, 3},
		{"count", "#3", []HistoryPoint{{1, 0, 1}, {2, 0, 2}}, 2},
		{"max", "#1", []HistoryPoint{{1, 0, 9}, {2, 0, 2}, {10001, 0, 11}}, 2},
		{"min", "2h", []HistoryPoint{{3000, 0, 1}, {4000, 0, 2}}, 1},
	} {
		got, err := ApplyFunctionAt(tc.fn, []string{tc.arg}, tc.points, at)
		if err != nil || got != tc.want {
			t.Errorf("%s(%s) got %v %v", tc.fn, tc.arg, got, err)
		}
	}
	for _, fn := range []string{"min", "max", "avg", "sum"} {
		if _, err := ApplyFunctionAt(fn, []string{"1d"}, nil, at); !errors.Is(err, expression.ErrNoData) {
			t.Fatal(fn, err)
		}
	}
	if _, err := Parse("{db:k[x,y].nodata(1d)}=0"); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"0s", "-1m", "5x", "5m,", "#0", "18446744073709551616", "999999999d", "5m)junk(", "#1"} {
		if _, err := Parse("1=1 or {db:k.nodata(" + arg + ")}>0"); err == nil {
			t.Error(arg)
		}
		if _, err := ApplyFunction("nodata", []string{arg}, nil); err == nil {
			t.Error(arg)
		}
	}
}
