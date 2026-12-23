package alerting

import (
	"context"
	"testing"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

type fakeCorrStore struct {
	rules []model.EventCorrelation
	roots map[string]uint64 // key: "corrid:groupkey" -> root eventid
	links []model.EventCorrelationLink
}

func (f *fakeCorrStore) ListEventCorrelations(context.Context) ([]model.EventCorrelation, error) {
	return f.rules, nil
}

func (f *fakeCorrStore) FindCorrelationRoot(_ context.Context, correlationID uint64, groupKey string) (uint64, error) {
	if f.roots == nil {
		return 0, store.ErrNotFound
	}
	if r, ok := f.roots[corrKey(correlationID, groupKey)]; ok {
		return r, nil
	}
	return 0, store.ErrNotFound
}

func (f *fakeCorrStore) RecordCorrelationRoot(_ context.Context, correlationID uint64, groupKey string, rootEventID uint64) error {
	if f.roots == nil {
		f.roots = map[string]uint64{}
	}
	f.roots[corrKey(correlationID, groupKey)] = rootEventID
	return nil
}

func (f *fakeCorrStore) RecordCorrelationLink(_ context.Context, correlationID, rootEventID, childEventID uint64) error {
	f.links = append(f.links, model.EventCorrelationLink{CorrelationID: correlationID, RootEventID: rootEventID, ChildEventID: childEventID})
	return nil
}

func corrKey(cid uint64, key string) string {
	return string(rune(cid)) + ":" + key
}

func TestCorrelateRootThenChild(t *testing.T) {
	f := &fakeCorrStore{
		rules: []model.EventCorrelation{
			{CorrelationID: 1, GroupBy: "tag", GroupKey: "{SERVICE}", Action: "link", Status: 0},
		},
	}
	eng := NewCorrelationEngine(f)
	ctx := context.Background()

	// Первое событие — root.
	res, err := eng.Correlate(ctx, CorrelationInput{EventID: 100, Tags: map[string]string{"{SERVICE}": "payments"}})
	if err != nil || !res.IsRoot {
		t.Fatalf("first event should be root: %+v err=%v", res, err)
	}

	// Второе событие с тем же тегом — linked child.
	res, err = eng.Correlate(ctx, CorrelationInput{EventID: 101, Tags: map[string]string{"{SERVICE}": "payments"}})
	if err != nil || res.IsRoot || !res.Linked || res.RootEventID == nil || *res.RootEventID != 100 {
		t.Fatalf("second event should be linked child: %+v err=%v", res, err)
	}
	if len(f.links) != 1 {
		t.Fatalf("expected 1 link, got %d", len(f.links))
	}
}

func TestCorrelateSuppress(t *testing.T) {
	f := &fakeCorrStore{
		rules: []model.EventCorrelation{
			{CorrelationID: 1, GroupBy: "host", Action: "suppress", Status: 0},
		},
	}
	eng := NewCorrelationEngine(f)
	ctx := context.Background()

	eng.Correlate(ctx, CorrelationInput{EventID: 1, HostID: 42})
	res, err := eng.Correlate(ctx, CorrelationInput{EventID: 2, HostID: 42})
	if err != nil || res.IsRoot || !res.Suppressed {
		t.Fatalf("expected suppressed child: %+v err=%v", res, err)
	}
}

func TestCorrelateNoRule(t *testing.T) {
	f := &fakeCorrStore{rules: nil}
	eng := NewCorrelationEngine(f)
	res, err := eng.Correlate(context.Background(), CorrelationInput{EventID: 1})
	if err != nil || !res.IsRoot {
		t.Fatalf("no rules -> root: %+v err=%v", res, err)
	}
}

func TestCorrelateNoCycle(t *testing.T) {
	// Множество событий с одним ключом: первое — root, остальные — linked children.
	// Ни одно вторичное событие не становится новым root (нет цикла).
	f := &fakeCorrStore{
		rules: []model.EventCorrelation{
			{CorrelationID: 1, GroupBy: "tag", GroupKey: "{SERVICE}", Action: "link", Status: 0},
		},
	}
	eng := NewCorrelationEngine(f)
	ctx := context.Background()

	res, _ := eng.Correlate(ctx, CorrelationInput{EventID: 1, Tags: map[string]string{"{SERVICE}": "payments"}})
	if !res.IsRoot {
		t.Fatal("first event should be root")
	}
	for i := 2; i <= 30; i++ {
		res, err := eng.Correlate(ctx, CorrelationInput{EventID: uint64(i), Tags: map[string]string{"{SERVICE}": "payments"}})
		if err != nil || res.IsRoot || res.RootEventID == nil || *res.RootEventID != 1 {
			t.Fatalf("event %d should be linked child of root 1: %+v err=%v", i, res, err)
		}
	}
	if len(f.links) != 29 {
		t.Fatalf("expected 29 links, got %d", len(f.links))
	}
}

func TestCorrelateDeterministicOrder(t *testing.T) {
	// Два правила на одно событие: первое (по порядку) выигрывает.
	f := &fakeCorrStore{
		rules: []model.EventCorrelation{
			{CorrelationID: 1, GroupBy: "host", Action: "suppress", Status: 0},
			{CorrelationID: 2, GroupBy: "host", Action: "link", Status: 0},
		},
	}
	eng := NewCorrelationEngine(f)
	ctx := context.Background()

	eng.Correlate(ctx, CorrelationInput{EventID: 1, HostID: 42})
	res, err := eng.Correlate(ctx, CorrelationInput{EventID: 2, HostID: 42})
	if err != nil || res.IsRoot || !res.Suppressed {
		t.Fatalf("first rule (suppress) should win: %+v err=%v", res, err)
	}
}

func TestAlertEventSameRoot(t *testing.T) {
	f := &fakeCorrStore{rules: []model.EventCorrelation{{CorrelationID: 1, GroupBy: "host", Action: "link"}}}
	engine := NewCorrelationEngine(f)
	for range 3 {
		result, err := engine.Correlate(t.Context(), CorrelationInput{EventID: 17, HostID: 8})
		if err != nil || !result.IsRoot || len(f.links) > 0 {
			t.Fatal(result, err, f.links)
		}
	}
}
