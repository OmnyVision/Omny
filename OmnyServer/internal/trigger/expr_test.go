package trigger

import "testing"

type fakeProvider map[string]float64

func (f fakeProvider) Function(host, key, fn string, params []string) (float64, error) {
	id := host + ":" + key + ":" + fn
	return f[id], nil
}

func mustParse(t *testing.T, s string) Node {
	t.Helper()
	n, err := Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return n
}

func eval(t *testing.T, n Node, p DataProvider) float64 {
	t.Helper()
	v, err := n.Eval(p)
	if err != nil {
		t.Fatalf("Eval: %v", err)
	}
	return v
}

func TestParseFuncRef(t *testing.T) {
	n := mustParse(t, `{web-01:system.cpu.load[all,avg1].last()}>5`)
	fn, ok := n.(BinaryOp)
	if !ok {
		t.Fatalf("expected BinaryOp, got %T", n)
	}
	ref, ok := fn.L.(FuncNode)
	if !ok {
		t.Fatalf("expected FuncNode, got %T", fn.L)
	}
	if ref.Host != "web-01" || ref.ItemKey != "system.cpu.load[all,avg1]" || ref.Function != "last" {
		t.Fatalf("ref = %+v", ref)
	}
	if fn.Op != ">" {
		t.Fatalf("op = %q", fn.Op)
	}
}

func TestEvalComparison(t *testing.T) {
	p := fakeProvider{"h:item:last": 6}
	n := mustParse(t, `{h:item.last()}>5`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}

	n = mustParse(t, `{h:item.last()}<5`)
	if v := eval(t, n, p); v != 0 {
		t.Fatalf("got %v, want 0", v)
	}
}

func TestEvalLogical(t *testing.T) {
	p := fakeProvider{"a:x:last": 6, "b:y:last": 2}
	n := mustParse(t, `{a:x.last()}>5 and {b:y.last()}>1`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}

	n = mustParse(t, `{a:x.last()}>10 or {b:y.last()}>1`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}

	n = mustParse(t, `not {a:x.last()}>5`)
	if v := eval(t, n, p); v != 0 {
		t.Fatalf("got %v, want 0", v)
	}
}

func TestEvalArithmetic(t *testing.T) {
	p := fakeProvider{"a:x:last": 6, "b:y:last": 2}
	n := mustParse(t, `{a:x.last()} + {b:y.last()} > 5`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}

	n = mustParse(t, `({a:x.last()} - 2) * {b:y.last()} = 8`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}
}

func TestDefaultFunctionIsLast(t *testing.T) {
	p := fakeProvider{"h:item:last": 3}
	n := mustParse(t, `{h:item}>1`)
	if v := eval(t, n, p); v != 1 {
		t.Fatalf("got %v, want 1", v)
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{
		`{h:item.last()`,    // unclosed brace
		`{h:item.last()}>`,  // missing operand
		`foo > 5`,           // bare word
		`{h:item.last()} >`, // dangling operator
	} {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) expected error", s)
		}
	}
}
