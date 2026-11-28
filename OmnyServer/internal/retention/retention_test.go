package retention

import (
	"testing"

	"omny.dev/server/internal/model"
)

func TestResolvePrecedence(t *testing.T) {
	global := model.RetentionPolicy{PolicyID: 1, Name: "global", HistoryDays: 90, TrendsDays: 365}
	group := model.RetentionPolicy{PolicyID: 2, Name: "group", HistoryDays: 30, TrendsDays: 180}
	item := model.RetentionPolicy{PolicyID: 3, Name: "item", HistoryDays: 7, TrendsDays: 30}

	policies := map[uint64]model.RetentionPolicy{1: global, 2: group, 3: item}
	itemID := uint64(100)
	groupID := uint64(10)

	bindings := []model.RetentionBinding{
		{PolicyID: 1, ScopeType: ScopeGlobal},
		{PolicyID: 2, ScopeType: ScopeGroup, ScopeID: &groupID},
		{PolicyID: 3, ScopeType: ScopeItem, ScopeID: &itemID},
	}

	// item scope wins.
	p, scope, ok := Resolve(policies, bindings, itemID, []uint64{groupID})
	if !ok || p.PolicyID != 3 || scope != ScopeItem {
		t.Fatalf("expected item policy, got %+v scope=%q", p, scope)
	}

	// without item binding, group wins.
	p, scope, ok = Resolve(policies, bindings[:2], itemID, []uint64{groupID})
	if !ok || p.PolicyID != 2 || scope != ScopeGroup {
		t.Fatalf("expected group policy, got %+v scope=%q", p, scope)
	}

	// without group binding, global wins.
	p, scope, ok = Resolve(policies, bindings[:1], itemID, []uint64{groupID})
	if !ok || p.PolicyID != 1 || scope != ScopeGlobal {
		t.Fatalf("expected global policy, got %+v scope=%q", p, scope)
	}
}

func TestResolveNotFound(t *testing.T) {
	if _, _, ok := Resolve(map[uint64]model.RetentionPolicy{}, nil, 1, nil); ok {
		t.Fatal("expected no policy")
	}
}
