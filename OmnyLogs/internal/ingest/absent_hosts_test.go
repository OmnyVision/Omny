package ingest

import (
	"testing"
	"time"

	"omny.dev/proto/access"
)

func TestAbsenceNeedsFreshCutForSameID(t *testing.T) {
	var missing absentHosts
	now := time.Now()
	later := now.Add(access.TTL + 2*access.Skew + time.Second)
	for _, step := range []struct {
		id         string
		generation int64
		at         time.Time
		want       bool
	}{
		{"a", 1, now, false},
		{"a", 2, now, false},
		{"a", 1, later, false},
		{"b", 2, later, false},
		{"a", 2, later, true},
	} {
		if got := missing.confirmed([32]byte{}, step.id, step.generation, step.at); got != step.want {
			t.Fatal(step, got)
		}
	}
	if missing.confirmed([32]byte{1}, "a", 2, later) {
		t.Fatal("unrelated payload")
	}
}
