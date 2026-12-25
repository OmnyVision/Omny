package lld

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestIS47Prototype(t *testing.T) {
	f := &fakeStore{}
	e := NewEngine(f)
	m := map[string]string{"{#KEY}": "disk"}
	p := model.TriggerPrototype{Expression: "{h:{#KEY}.nodata(5m)}=1"}
	if err := e.materializeTrigger(t.Context(), 1, p, m); err != nil {
		t.Fatal(err)
	}
	p.Expression = "{h:{#KEY}.avg(0m)}=1"
	if err := e.materializeTrigger(t.Context(), 1, p, m); err == nil {
		t.Fatal("invalid window accepted")
	}
	if len(f.triggers) != 1 || f.triggers[0].Expression != "{h:disk.nodata(5m)}=1" {
		t.Fatal(f.triggers)
	}
}
