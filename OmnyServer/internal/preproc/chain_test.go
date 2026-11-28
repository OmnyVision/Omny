package preproc

import "testing"

func TestMultiplier(t *testing.T) {
	c := Chain{{Type: StepMultiplier, Params: "2"}}
	out, err := c.Apply("3.5")
	if err != nil {
		t.Fatal(err)
	}
	if out != "7" {
		t.Fatalf("got %q, want 7", out)
	}
}

func TestTrim(t *testing.T) {
	c := Chain{{Type: StepTrim}}
	out, err := c.Apply("  hello  ")
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello" {
		t.Fatalf("got %q, want hello", out)
	}
}

func TestRegex(t *testing.T) {
	c := Chain{{Type: StepRegex, Params: "ERROR: (.*)\n\\1"}}
	out, err := c.Apply("ERROR: disk full")
	if err != nil {
		t.Fatal(err)
	}
	if out != "disk full" {
		t.Fatalf("got %q, want 'disk full'", out)
	}
}

func TestChainOrder(t *testing.T) {
	c := Chain{
		{Type: StepTrim},
		{Type: StepMultiplier, Params: "10"},
	}
	out, err := c.Apply(" 5 ")
	if err != nil {
		t.Fatal(err)
	}
	if out != "50" {
		t.Fatalf("got %q, want 50", out)
	}
}

func TestUnknownStepPassthrough(t *testing.T) {
	c := Chain{{Type: 999, Params: ""}}
	out, err := c.Apply("value")
	if err != nil {
		t.Fatal(err)
	}
	if out != "value" {
		t.Fatalf("got %q, want value", out)
	}
}

func TestEmptyChain(t *testing.T) {
	out, err := Chain(nil).Apply("value")
	if err != nil {
		t.Fatal(err)
	}
	if out != "value" {
		t.Fatalf("got %q, want value", out)
	}
}
