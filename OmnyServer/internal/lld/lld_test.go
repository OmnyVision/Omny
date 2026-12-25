package lld

import (
	"context"
	"errors"
	"testing"
	"time"

	"omny.dev/server/internal/model"
)

var errNotFound = errors.New("not found")

type fakeStore struct {
	items      []model.Item
	latest     map[uint64]string
	itemProtos []model.ItemPrototype
	trigProtos []model.TriggerPrototype
	filters    []model.LLDFilter
	overrides  []model.LLDOverride
	objects    []model.DiscoveredObject
	created    int
	updated    int
	triggers   []model.Trigger
}

func (f *fakeStore) ListItemsByHost(_ context.Context, _ uint64) ([]model.Item, error) {
	return f.items, nil
}
func (f *fakeStore) GetLatestValue(_ context.Context, itemID uint64) (string, error) {
	if f.latest == nil {
		return "", errNotFound
	}
	v, ok := f.latest[itemID]
	if !ok {
		return "", errNotFound
	}
	return v, nil
}
func (f *fakeStore) UpsertDiscoveredItem(_ context.Context, _ model.DiscoveredObject, it model.Item) (bool, error) {
	for i, current := range f.items {
		if current.HostID == it.HostID && current.Key == it.Key {
			it.ItemID = current.ItemID
			f.items[i] = it
			f.updated++
			return false, nil
		}
	}
	it.ItemID = uint64(len(f.items) + 1)
	f.items = append(f.items, it)
	f.created++
	return true, nil
}
func (f *fakeStore) ListItemPrototypes(_ context.Context, _ uint64) ([]model.ItemPrototype, error) {
	return f.itemProtos, nil
}
func (f *fakeStore) ListTriggerPrototypes(_ context.Context, _ uint64) ([]model.TriggerPrototype, error) {
	return f.trigProtos, nil
}
func (f *fakeStore) ListLLDFilters(_ context.Context, _ uint64) ([]model.LLDFilter, error) {
	return f.filters, nil
}
func (f *fakeStore) ListLLDOverrides(_ context.Context, _ uint64) ([]model.LLDOverride, error) {
	return f.overrides, nil
}
func (f *fakeStore) ListDiscoveredObjects(_ context.Context, _ uint64) ([]model.DiscoveredObject, error) {
	return f.objects, nil
}
func (f *fakeStore) UpsertDiscoveredObject(_ context.Context, o model.DiscoveredObject) (model.DiscoveredObject, error) {
	for i := range f.objects {
		if f.objects[i].DiscoveryKey == o.DiscoveryKey {
			f.objects[i].State = "active"
			f.objects[i].LastSeen = time.Now()
			return f.objects[i], nil
		}
	}
	o.ID = uint64(len(f.objects) + 1)
	o.State = "active"
	o.FirstSeen = time.Now()
	o.LastSeen = time.Now()
	f.objects = append(f.objects, o)
	return o, nil
}
func (f *fakeStore) UpdateDiscoveredObjectState(_ context.Context, o model.DiscoveredObject, state string) (bool, error) {
	for i := range f.objects {
		if f.objects[i].ID == o.ID && f.objects[i].Generation == o.Generation && f.objects[i].State == o.State {
			f.objects[i].State = state
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStore) CreateLLDRun(_ context.Context, _ model.LLDRun) (model.LLDRun, error) {
	return model.LLDRun{}, nil
}
func (f *fakeStore) UpsertDiscoveredTrigger(_ context.Context, _ uint64, _ model.TriggerPrototype, t model.Trigger) error {
	t.TriggerID = uint64(len(f.triggers) + 1)
	f.triggers = append(f.triggers, t)
	return nil
}
func (f *fakeStore) AddTriggerFunction(_ context.Context, _, _ uint64, _ string) error {
	return nil
}

func TestExpand(t *testing.T) {
	m := map[string]string{"{#FSNAME}": "/data"}
	if got := Expand("vfs.fs.size[{#FSNAME},free]", m); got != "vfs.fs.size[/data,free]" {
		t.Fatalf("Expand = %q", got)
	}
}

func TestDiscoveryKeyDeterministic(t *testing.T) {
	a := DiscoveryKey(map[string]string{"{#FSNAME}": "/", "{#FSTYPE}": "ext4"})
	b := DiscoveryKey(map[string]string{"{#FSTYPE}": "ext4", "{#FSNAME}": "/"})
	if a != b {
		t.Fatalf("discovery key not deterministic: %q vs %q", a, b)
	}
}

func TestParseDiscoveryJSON(t *testing.T) {
	arr, err := ParseDiscoveryJSON(`[{"{#FSNAME}":"/","{#FSTYPE}":"ext4"}]`)
	if err != nil || len(arr) != 1 {
		t.Fatalf("array parse: %v %v", arr, err)
	}
	single, err := ParseDiscoveryJSON(`{"{#FSNAME}":"/"}`)
	if err != nil || len(single) != 1 {
		t.Fatalf("single parse: %v %v", single, err)
	}
	if _, err := ParseDiscoveryJSON(`not json`); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}

func TestApplyFilters(t *testing.T) {
	objects := []map[string]string{
		{"{#FSNAME}": "/", "{#FSTYPE}": "ext4"},
		{"{#FSNAME}": "/data", "{#FSTYPE}": "xfs"},
		{"{#FSNAME}": "/tmp", "{#FSTYPE}": "tmpfs"},
	}
	filters := []model.LLDFilter{
		{Macro: "{#FSTYPE}", Operator: "not_matches", Pattern: "tmpfs"},
	}
	out := applyFilters(objects, filters)
	if len(out) != 2 {
		t.Fatalf("expected 2 objects after filter, got %d", len(out))
	}
}

func TestOverrideDelay(t *testing.T) {
	obj := map[string]string{"{#FSNAME}": "/data"}
	overrides := []model.LLDOverride{
		{Condition: map[string]any{"macro": "{#FSNAME}", "operator": "matches", "pattern": "/data.*"}, Operation: map[string]any{"set": map[string]any{"delay": "120"}}},
	}
	if d := overrideDelay(obj, overrides); d != "120" {
		t.Fatalf("override delay = %q, want 120", d)
	}
	// Не совпадает — пусто.
	obj2 := map[string]string{"{#FSNAME}": "/tmp"}
	if d := overrideDelay(obj2, overrides); d != "" {
		t.Fatalf("non-matching override delay = %q, want empty", d)
	}
}

func TestEngineRunIdempotent(t *testing.T) {
	f := &fakeStore{
		latest: map[uint64]string{
			1: `[{"{#FSNAME}":"/","{#FSTYPE}":"ext4"},{"{#FSNAME}":"/data","{#FSTYPE}":"xfs"}]`,
		},
		itemProtos: []model.ItemPrototype{
			{LLDRuleID: 1, Name: "Free disk {#FSNAME}", Key: "vfs.fs.size[{#FSNAME},free]", ValueType: 3, Delay: "60"},
		},
	}
	// discovery item
	f.items = append(f.items, model.Item{ItemID: 1, HostID: 10, Key: "vfs.fs.discovery"})

	eng := NewEngine(f)
	rule := model.LLDRule{LLDRuleID: 1, HostID: 10, Key: "vfs.fs.discovery", GracePeriod: 1800}

	res, err := eng.Run(context.Background(), rule)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 2 {
		t.Fatalf("first run created = %d, want 2", res.Created)
	}

	// Повторный запуск — 0 created, 0 duplicates.
	res2, err := eng.Run(context.Background(), rule)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Created != 0 {
		t.Fatalf("second run created = %d, want 0", res2.Created)
	}
	if len(f.items) != 3 { // discovery item + 2 materialized
		t.Fatalf("items = %d, want 3 (no duplicates)", len(f.items))
	}
}

func TestGracePeriod(t *testing.T) {
	f := &fakeStore{
		latest: map[uint64]string{
			1: `[{"{#FSNAME}":"/"}]`,
		},
		itemProtos: []model.ItemPrototype{
			{LLDRuleID: 1, Name: "Free disk {#FSNAME}", Key: "vfs.fs.size[{#FSNAME},free]", ValueType: 3, Delay: "60"},
		},
	}
	f.items = append(f.items, model.Item{ItemID: 1, HostID: 10, Key: "vfs.fs.discovery"})

	eng := NewEngine(f)
	base := time.Now()
	eng.SetClock(func() time.Time { return base })
	rule := model.LLDRule{LLDRuleID: 1, HostID: 10, Key: "vfs.fs.discovery", GracePeriod: 1800}

	// Первый запуск: объект "/" создан.
	if _, err := eng.Run(context.Background(), rule); err != nil {
		t.Fatal(err)
	}

	// Второй запуск: discovery вернул пустой массив — объект исчез → stale.
	f.latest[1] = `[]`
	if _, err := eng.Run(context.Background(), rule); err != nil {
		t.Fatal(err)
	}
	if len(f.objects) != 1 || f.objects[0].State != "stale" {
		t.Fatalf("object should be stale: %+v", f.objects)
	}

	// Третий запуск после grace period → removed.
	eng.SetClock(func() time.Time { return base.Add(2000 * time.Second) })
	if _, err := eng.Run(context.Background(), rule); err != nil {
		t.Fatal(err)
	}
	if f.objects[0].State != "removed" {
		t.Fatalf("object should be removed: %+v", f.objects[0])
	}
}
