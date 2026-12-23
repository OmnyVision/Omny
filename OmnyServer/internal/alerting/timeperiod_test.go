package alerting

import (
	"testing"
	"time"

	"omny.dev/server/internal/model"
)

func monday(t *testing.T, h, m int) time.Time {
	// 2026-11-16 — понедельник.
	return time.Date(2026, 11, 16, h, m, 0, 0, time.UTC)
}

func TestParseTimePeriodEntries(t *testing.T) {
	cfg := map[string]any{
		"periods": []any{
			map[string]any{"day_of_week": float64(-1), "start": "09:00", "end": "18:00"},
		},
	}
	entries := ParseTimePeriodEntries(cfg)
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].StartTime != "09:00" || entries[0].EndTime != "18:00" || entries[0].DayOfWeek != -1 {
		t.Fatalf("entry = %+v", entries[0])
	}
}

func TestTimePeriodIsActive(t *testing.T) {
	entries := []model.TimePeriodEntry{
		{DayOfWeek: -1, StartTime: "09:00", EndTime: "18:00"},
	}
	// Понедельник 12:00 — активен.
	if !TimePeriodIsActive(entries, monday(t, 12, 0)) {
		t.Error("12:00 should be active")
	}
	// Понедельник 08:00 — не активен.
	if TimePeriodIsActive(entries, monday(t, 8, 0)) {
		t.Error("08:00 should not be active")
	}
	// Понедельник 20:00 — не активен.
	if TimePeriodIsActive(entries, monday(t, 20, 0)) {
		t.Error("20:00 should not be active")
	}
}

func TestTimePeriodCrossMidnight(t *testing.T) {
	// 22:00–02:00 — пересечение полуночи.
	entries := []model.TimePeriodEntry{{DayOfWeek: -1, StartTime: "22:00", EndTime: "02:00"}}
	if !TimePeriodIsActive(entries, monday(t, 23, 0)) {
		t.Error("23:00 should be active")
	}
	if !TimePeriodIsActive(entries, monday(t, 1, 0)) {
		t.Error("01:00 should be active")
	}
	if TimePeriodIsActive(entries, monday(t, 12, 0)) {
		t.Error("12:00 should not be active")
	}
}

func TestTimePeriodDayOfWeek(t *testing.T) {
	// Только будни (1=Пн .. 5=Пт).
	entries := []model.TimePeriodEntry{{DayOfWeek: 1, StartTime: "00:00", EndTime: "23:59"}}
	if !TimePeriodIsActive(entries, monday(t, 12, 0)) {
		t.Error("Monday should be active")
	}
	// Воскресенье (0) не активно.
	sun := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	if TimePeriodIsActive(entries, sun) {
		t.Error("Sunday should not be active")
	}
}

func TestAlertEventPeriod(t *testing.T) {
	entries, err := checkedPeriods(map[string]any{"periods": []any{map[string]any{"start": "22:00", "end": "02:00"}}})
	if err != nil {
		t.Fatal(err)
	}
	for h, want := range map[int]bool{21: false, 22: true, 0: true, 1: true, 2: false} {
		if TimePeriodIsActive(entries, monday(t, h, 0)) != want {
			t.Fatal(h)
		}
	}
	for _, bad := range []string{"-1:00", "25:30", "22:60", "x"} {
		if _, err := parseClock(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
