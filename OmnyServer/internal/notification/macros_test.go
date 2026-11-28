package notification

import "testing"

func TestExpandMacros(t *testing.T) {
	vars := map[string]string{
		MacroTriggerName: "Database connection unavailable",
		MacroEventID:     "123",
		MacroHostName:    "vm-prod-00023",
	}

	got := ExpandMacros("Problem {TRIGGER.NAME} on {HOST.NAME} (event {EVENT.ID})", vars)
	want := "Problem Database connection unavailable on vm-prod-00023 (event 123)"
	if got != want {
		t.Errorf("ExpandMacros() = %q, want %q", got, want)
	}
}

func TestExpandMacrosLeavesUnknown(t *testing.T) {
	got := ExpandMacros("{UNKNOWN.MACRO} and {$CUSTOM}", map[string]string{})
	want := "{UNKNOWN.MACRO} and {$CUSTOM}"
	if got != want {
		t.Errorf("ExpandMacros() = %q, want %q", got, want)
	}
}
