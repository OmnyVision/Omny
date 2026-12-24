package preproc

import "testing"

func TestJSONPathNumbers(t *testing.T) {
	for _, tc := range []struct{ name, path, doc, want string }{
		{"integer", "$.x", `{"x":9007199254740993}`, "9007199254740993"},
		{"string", "$.x", `{"x":"9007199254740993"}`, "9007199254740993"},
		{"fraction", "$.x", `{"x":12.50}`, "12.5"},
		{"exponent", "$.x", `{"x":1.25e3}`, "1250"},
		{"whitespace", "$.x", "{\"x\":42} \t\n", "42"},
		{"array", "$.a[0]", `{"a":[9223372036854775807]}`, "9223372036854775807"},
		{"numeric filter", `$[?(@.n==2)].x`, `[{"n":2.0,"x":9007199254740993},{"n":"2","x":11}]`, "[9007199254740993]"},
		{"fraction filter", `$[?(@.n==1.25)].x`, `[{"n":125e-2,"x":2},{"n":2,"x":0}]`, "[2]"},
		{"large filter", `$[?(@.n==9007199254740993)].x`, `[{"n":9007199254740992,"x":0},{"n":9007199254740993,"x":1}]`, "[1]"},
		{"negative filter", `$[?(@.n == -9007199254740993)].x`, `[{"n":-9007199254740992,"x":0},{"n":-9007199254740993,"x":1}]`, "[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jsonPathExtract(tc.path, tc.doc)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v want %q", got, err, tc.want)
			}
		})
	}
	for _, doc := range []string{`{"x":1} {"x":2}`, `{"x":1} trailing`, `{"x":1} null`, `{"x":1e999}`} {
		if _, err := jsonPathExtract("$.x", doc); err == nil {
			t.Errorf("accepted %q", doc)
		}
	}
}
