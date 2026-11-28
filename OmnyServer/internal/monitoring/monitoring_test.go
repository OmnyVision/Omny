package monitoring

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestParseDelaySeconds(t *testing.T) {
	cases := map[string]int64{
		"30":  30,
		"60s": 60,
		"5m":  300,
		"1h":  3600,
		"1d":  86400,
		"":    60,
		"bad": 60,
	}
	for in, want := range cases {
		if got := ParseDelaySeconds(in); got != want {
			t.Errorf("ParseDelaySeconds(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestComputeFreshness(t *testing.T) {
	now := int64(1000000)
	items := []model.ItemWithState{
		{HostID: 1, Status: 0, Delay: "30", LastClock: now - 10},   // fresh (10 <= 45)
		{HostID: 2, Status: 0, Delay: "30", LastClock: now - 60},   // late (45 < 60 <= 90)
		{HostID: 3, Status: 0, Delay: "30", LastClock: now - 120},  // stale (> 90)
		{HostID: 4, Status: 0, Delay: "30", LastClock: 0},          // never received
		{HostID: 5, Status: 1, Delay: "30", LastClock: now - 10},   // disabled
		{HostID: 6, Status: 0, Delay: "30", LastClock: now - 1000}, // unavailable (> 300)
	}

	m := Compute(now, items)

	if m[1].Freshness != "fresh" || m[1].Availability != "available" {
		t.Errorf("host 1: %+v", m[1])
	}
	if m[2].Freshness != "late" {
		t.Errorf("host 2: %+v", m[2])
	}
	if m[3].Freshness != "stale" || m[3].Availability != "degraded" {
		t.Errorf("host 3: %+v", m[3])
	}
	if m[4].Freshness != "never_received" || m[4].Availability != "unknown" {
		t.Errorf("host 4: %+v", m[4])
	}
	if m[5].Freshness != "disabled" || m[5].Availability != "disabled" {
		t.Errorf("host 5: %+v", m[5])
	}
	if m[6].Availability != "unavailable" {
		t.Errorf("host 6: %+v", m[6])
	}
}

func TestComputeMetricCounts(t *testing.T) {
	now := int64(1000000)
	items := []model.ItemWithState{
		{HostID: 1, Status: 0, Delay: "30", LastClock: now - 10},  // received, fresh
		{HostID: 1, Status: 0, Delay: "30", LastClock: now - 120}, // received, stale
		{HostID: 1, Status: 0, Delay: "30", LastClock: 0},         // enabled, missing
		{HostID: 1, Status: 1, Delay: "30", LastClock: now - 10},  // disabled, ignored
		{HostID: 2, Status: 0, Delay: "30", LastClock: 0},         // enabled, missing
	}

	m := Compute(now, items)

	if m[1].ExpectedMetrics != 3 || m[1].ReceivedMetrics != 2 || m[1].MissingMetrics != 1 || m[1].StaleMetrics != 1 {
		t.Errorf("host 1 counts: %+v", m[1])
	}
	if m[2].ExpectedMetrics != 1 || m[2].ReceivedMetrics != 0 || m[2].MissingMetrics != 1 {
		t.Errorf("host 2 counts: %+v", m[2])
	}
}

func TestBuildSummary(t *testing.T) {
	hosts := []model.Host{
		{HostID: 1, Status: 0},
		{HostID: 2, Status: 0},
		{HostID: 3, Status: 0},
		{HostID: 4, Status: 0},
		{HostID: 5, Status: 1}, // disabled
	}
	now := int64(1000000)
	mon := Compute(now, []model.ItemWithState{
		{HostID: 1, Status: 0, Delay: "30", LastClock: now - 10},
		{HostID: 2, Status: 0, Delay: "30", LastClock: now - 120},
		{HostID: 3, Status: 0, Delay: "30", LastClock: 0},
		{HostID: 4, Status: 0, Delay: "30", LastClock: now - 1000},
	})

	s := BuildSummary(hosts, mon, 7)

	if s.TotalHosts != 5 {
		t.Errorf("TotalHosts = %d", s.TotalHosts)
	}
	if s.FreshHosts != 1 || s.StaleHosts != 2 || s.NeverReceivedHosts != 1 {
		t.Errorf("summary: %+v", s)
	}
	if s.AvailableHosts != 1 || s.DegradedHosts != 1 || s.UnavailableHosts != 1 {
		t.Errorf("summary availability: %+v", s)
	}
	if s.DisabledHosts != 1 {
		t.Errorf("DisabledHosts = %d", s.DisabledHosts)
	}
	if s.OpenProblems != 7 {
		t.Errorf("OpenProblems = %d", s.OpenProblems)
	}
}
