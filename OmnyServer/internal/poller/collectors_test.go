package poller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"omny.dev/server/internal/model"
)

type fakeReader struct {
	items   []model.Item
	history map[uint64][]model.HistoryValue
}

func (f *fakeReader) ListItems(context.Context) ([]model.Item, error) { return f.items, nil }
func (f *fakeReader) GetItem(_ context.Context, id uint64) (model.Item, error) {
	for _, it := range f.items {
		if it.ItemID == id {
			return it, nil
		}
	}
	return model.Item{}, nil
}
func (f *fakeReader) QueryHistory(_ context.Context, itemIDs []uint64, _, _ int64) ([]model.HistoryValue, error) {
	var out []model.HistoryValue
	for _, id := range itemIDs {
		out = append(out, f.history[id]...)
	}
	return out, nil
}

func TestHTTPCollector(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		if r.Header.Get("X-Test") != "1" {
			t.Errorf("missing header X-Test")
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()

	c := NewHTTPCollector()
	item := model.Item{
		Type:      model.ItemTypeHTTP,
		ValueType: model.ValueTypeStr,
		Params:    map[string]any{"url": srv.URL},
		Headers:   map[string]any{"X-Test": "1"},
	}
	res, err := c.Collect(context.Background(), item, model.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "hello" {
		t.Fatalf("value = %q", res.Value)
	}
}

func TestHTTPCollectorStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewHTTPCollector()
	item := model.Item{Type: model.ItemTypeHTTP, Params: map[string]any{"url": srv.URL}}
	_, err := c.Collect(context.Background(), item, model.Host{})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestCalculatedCollector(t *testing.T) {
	r := &fakeReader{
		items: []model.Item{
			{ItemID: 1, HostID: 10, Key: "system.cpu.util"},
		},
		history: map[uint64][]model.HistoryValue{
			1: {{ItemID: 1, Value: "40"}},
		},
	}
	c := NewCalculatedCollector(r)
	item := model.Item{
		HostID: 10,
		Type:   model.ItemTypeCalculated,
		Params: map[string]any{"expression": "last(system.cpu.util) * 2"},
	}
	res, err := c.Collect(context.Background(), item, model.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "80" {
		t.Fatalf("value = %q, want 80", res.Value)
	}
}

func TestAggregateCollector(t *testing.T) {
	r := &fakeReader{
		items: []model.Item{
			{ItemID: 1, HostID: 1, Key: "system.cpu.util"},
			{ItemID: 2, HostID: 2, Key: "system.cpu.util"},
		},
		history: map[uint64][]model.HistoryValue{
			1: {{ItemID: 1, Value: "10"}},
			2: {{ItemID: 2, Value: "30"}},
		},
	}
	c := NewAggregateCollector(r)
	item := model.Item{
		Type:   model.ItemTypeAggregate,
		Params: map[string]any{"function": "avg", "key": "system.cpu.util"},
	}
	res, err := c.Collect(context.Background(), item, model.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "20" {
		t.Fatalf("value = %q, want 20", res.Value)
	}
}

func TestDependentCollector(t *testing.T) {
	master := uint64(1)
	r := &fakeReader{
		items: []model.Item{
			{ItemID: 1, HostID: 10, Key: "agent.ping", ValueType: model.ValueTypeUint},
		},
		history: map[uint64][]model.HistoryValue{
			1: {{ItemID: 1, Value: "1", ValueType: model.ValueTypeUint}},
		},
	}
	c := NewDependentCollector(r)
	item := model.Item{Type: model.ItemTypeDependent, MasterItemID: &master}
	res, err := c.Collect(context.Background(), item, model.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Value != "1" {
		t.Fatalf("value = %q", res.Value)
	}
}

func TestDependentCycleDetection(t *testing.T) {
	// item 2 -> master 1 -> master 2 (цикл).
	m1 := uint64(1)
	m2 := uint64(2)
	r := &fakeReader{
		items: []model.Item{
			{ItemID: 1, MasterItemID: &m2},
			{ItemID: 2, MasterItemID: &m1},
		},
		history: map[uint64][]model.HistoryValue{},
	}
	c := NewDependentCollector(r)
	item := model.Item{Type: model.ItemTypeDependent, MasterItemID: &m1}
	_, err := c.Collect(context.Background(), item, model.Host{})
	if err == nil {
		t.Fatal("expected cycle error")
	}
}

func TestCalculatedTooManyFuncs(t *testing.T) {
	r := &fakeReader{items: []model.Item{}, history: map[uint64][]model.HistoryValue{}}
	c := NewCalculatedCollector(r)
	// 65 вызовов last() — превышает лимит.
	expr := ""
	for i := 0; i < 65; i++ {
		if i > 0 {
			expr += "+"
		}
		expr += "last(x)"
	}
	item := model.Item{Type: model.ItemTypeCalculated, Params: map[string]any{"expression": expr}}
	_, err := c.Collect(context.Background(), item, model.Host{})
	if err == nil {
		t.Fatal("expected too many funcs error")
	}
}

func TestRegistryGet(t *testing.T) {
	r := NewRegistry(NewHTTPCollector())
	if _, ok := r.Get(model.ItemTypeHTTP); !ok {
		t.Fatal("expected http collector")
	}
	if _, ok := r.Get(model.ItemTypeSNMP); ok {
		t.Fatal("unexpected snmp collector")
	}
}

func TestCollectError(t *testing.T) {
	e := &CollectError{Err: strconv.ErrSyntax, Retryable: true, Class: "network"}
	if !e.Retryable || e.Class != "network" {
		t.Fatal("collect error fields lost")
	}
}
