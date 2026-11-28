package alerting

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestMatchConditions(t *testing.T) {
	ev := EventContext{EventID: 1, Severity: 4, Name: "Database connection unavailable", HostName: "vm-prod-00023"}

	cases := []struct {
		name  string
		conds []model.ActionCondition
		want  bool
	}{
		{
			name:  "no conditions matches",
			conds: nil,
			want:  true,
		},
		{
			name: "severity >= 4 matches",
			conds: []model.ActionCondition{
				{ConditionType: CondSeverity, Operator: OpGTE, Value: "4"},
			},
			want: true,
		},
		{
			name: "severity >= 5 does not match",
			conds: []model.ActionCondition{
				{ConditionType: CondSeverity, Operator: OpGTE, Value: "5"},
			},
			want: false,
		},
		{
			name: "name contains Database",
			conds: []model.ActionCondition{
				{ConditionType: CondName, Operator: OpContains, Value: "Database"},
			},
			want: true,
		},
		{
			name: "name contains missing",
			conds: []model.ActionCondition{
				{ConditionType: CondName, Operator: OpContains, Value: "missing"},
			},
			want: false,
		},
		{
			name: "host equals",
			conds: []model.ActionCondition{
				{ConditionType: CondHost, Operator: OpEqual, Value: "vm-prod-00023"},
			},
			want: true,
		},
		{
			name: "all conditions must match",
			conds: []model.ActionCondition{
				{ConditionType: CondSeverity, Operator: OpGTE, Value: "4"},
				{ConditionType: CondName, Operator: OpContains, Value: "Database"},
			},
			want: true,
		},
		{
			name: "one failing condition fails all",
			conds: []model.ActionCondition{
				{ConditionType: CondSeverity, Operator: OpGTE, Value: "4"},
				{ConditionType: CondName, Operator: OpContains, Value: "memory"},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchConditions(tc.conds, ev); got != tc.want {
				t.Errorf("MatchConditions() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMatchSuppression(t *testing.T) {
	ev := EventContext{EventID: 1, Severity: 4, Name: "Database connection unavailable", HostName: "vm-prod-00023", ItemID: 10, HostID: 20, TriggerID: 30, Tags: map[string]string{"SERVICE": "payments"}}

	cases := []struct {
		name string
		sup  model.EventSuppression
		want bool
	}{
		{"empty conditions do not suppress", model.EventSuppression{}, false},
		{"severity_min matches", model.EventSuppression{Conditions: map[string]any{"severity_min": float64(4)}}, true},
		{"severity_min too high", model.EventSuppression{Conditions: map[string]any{"severity_min": float64(5)}}, false},
		{"name_contains matches", model.EventSuppression{Conditions: map[string]any{"name_contains": "Database"}}, true},
		{"name_contains misses", model.EventSuppression{Conditions: map[string]any{"name_contains": "memory"}}, false},
		{"host_contains matches", model.EventSuppression{Conditions: map[string]any{"host_contains": "prod-00023"}}, true},
		{"combined all match", model.EventSuppression{Conditions: map[string]any{"severity_min": float64(4), "name_contains": "Database"}}, true},
		{"combined one fails", model.EventSuppression{Conditions: map[string]any{"severity_min": float64(4), "name_contains": "memory"}}, false},
		{"item_id matches", model.EventSuppression{ItemID: uint64Ptr(10)}, true},
		{"item_id misses", model.EventSuppression{ItemID: uint64Ptr(11)}, false},
		{"host_id matches", model.EventSuppression{HostID: uint64Ptr(20)}, true},
		{"trigger_id matches", model.EventSuppression{TriggerID: uint64Ptr(30)}, true},
		{"tag_key matches", model.EventSuppression{TagKey: strPtr("SERVICE")}, true},
		{"tag_key+value matches", model.EventSuppression{TagKey: strPtr("SERVICE"), TagValue: strPtr("payments")}, true},
		{"tag_value misses", model.EventSuppression{TagKey: strPtr("SERVICE"), TagValue: strPtr("other")}, false},
		{"active_until expired", model.EventSuppression{Conditions: map[string]any{"severity_min": float64(4)}, ActiveUntil: 100}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchSuppression(tc.sup, ev, 1000); got != tc.want {
				t.Errorf("matchSuppression() = %v, want %v", got, tc.want)
			}
		})
	}
}

func uint64Ptr(v uint64) *uint64 { return &v }
func strPtr(v string) *string    { return &v }
