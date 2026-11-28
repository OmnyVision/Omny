package store

import (
	"testing"
	"time"
)

func TestStartOfWeek(t *testing.T) {
	// 2026-11-16 — понедельник (нужно проверить независимо от дня).
	mon := time.Date(2026, 11, 16, 15, 30, 0, 0, time.UTC)
	got := time.Unix(bucketStart(mon.Unix(), week, 4*day), 0).UTC()
	if got.Weekday() != time.Monday {
		t.Fatalf("weekday = %v, want Monday", got.Weekday())
	}
	if got.Hour() != 0 || got.Minute() != 0 || got.Second() != 0 {
		t.Fatalf("not truncated to midnight: %v", got)
	}
	// Воскресенье той же недели должно дать тот же понедельник.
	sun := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	if sunday := time.Unix(bucketStart(sun.Unix(), week, 4*day), 0).UTC(); sunday != got {
		t.Fatalf("startOfWeek(%v) = %v, want %v", sun, sunday, got)
	}
}
