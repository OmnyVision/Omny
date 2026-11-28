package trigger

import "testing"

func pts(vals ...float64) []HistoryPoint {
	out := make([]HistoryPoint, len(vals))
	for i, v := range vals {
		out[i] = HistoryPoint{Clock: int64(i), Value: v}
	}
	return out
}

func TestApplyFunction(t *testing.T) {
	v := pts(1, 2, 3, 4, 5)

	cases := []struct {
		fn     string
		params []string
		want   float64
	}{
		{"last", nil, 5},
		{"min", nil, 1},
		{"max", nil, 5},
		{"avg", nil, 3},
		{"sum", nil, 15},
		{"count", nil, 5},
		{"nodata", nil, 0},
		{"change", nil, 1},
		{"diff", nil, 1},
		{"min", []string{"#3"}, 3},
		{"max", []string{"#2"}, 5},
	}

	for _, c := range cases {
		got, err := ApplyFunction(c.fn, c.params, v)
		if err != nil {
			t.Fatalf("%s: %v", c.fn, err)
		}
		if got != c.want {
			t.Errorf("%s = %v, want %v", c.fn, got, c.want)
		}
	}
}

func TestNodataEmpty(t *testing.T) {
	got, err := ApplyFunction("nodata", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("nodata empty = %v, want 1", got)
	}
}
