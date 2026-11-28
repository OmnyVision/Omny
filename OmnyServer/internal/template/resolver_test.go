package template

import (
	"context"
	"errors"
	"testing"

	"omny.dev/server/internal/model"
)

type fakeStore struct {
	templates map[uint64]model.Template
	links     map[uint64][]model.TemplateLink
	macros    map[uint64][]model.TemplateMacro
	items     map[uint64][]model.Item
	triggers  map[uint64][]model.Trigger
}

func (f *fakeStore) GetTemplate(_ context.Context, id uint64) (model.Template, error) {
	t, ok := f.templates[id]
	if !ok {
		return model.Template{}, errors.New("not found")
	}
	return t, nil
}

func (f *fakeStore) ListTemplateLinks(_ context.Context, id uint64) ([]model.TemplateLink, error) {
	return f.links[id], nil
}

func (f *fakeStore) ListTemplateMacros(_ context.Context, id uint64) ([]model.TemplateMacro, error) {
	return f.macros[id], nil
}

func (f *fakeStore) ListItemsByTemplate(_ context.Context, id uint64) ([]model.Item, error) {
	return f.items[id], nil
}

func (f *fakeStore) ListTriggersByTemplate(_ context.Context, id uint64) ([]model.Trigger, error) {
	return f.triggers[id], nil
}

func TestCycleDetection(t *testing.T) {
	f := &fakeStore{
		templates: map[uint64]model.Template{
			1: {TemplateID: 1, Name: "A"},
			2: {TemplateID: 2, Name: "B"},
		},
		links: map[uint64][]model.TemplateLink{
			1: {{TemplateID: 1, ParentTemplateID: 2}},
			2: {{TemplateID: 2, ParentTemplateID: 1}},
		},
		macros: map[uint64][]model.TemplateMacro{},
		items:  map[uint64][]model.Item{},
	}

	r := NewResolver(f)
	if _, err := r.EffectiveMacros(context.Background(), 1); err == nil {
		t.Fatal("expected cycle error")
	}
}

func TestMacroPrecedence(t *testing.T) {
	f := &fakeStore{
		templates: map[uint64]model.Template{
			1: {TemplateID: 1, Name: "parent"},
			2: {TemplateID: 2, Name: "child"},
		},
		links: map[uint64][]model.TemplateLink{
			2: {{TemplateID: 2, ParentTemplateID: 1}},
		},
		macros: map[uint64][]model.TemplateMacro{
			1: {{TemplateID: 1, Macro: "{$X}", Value: "parent-value"}},
			2: {{TemplateID: 2, Macro: "{$X}", Value: "child-value"}},
		},
		items: map[uint64][]model.Item{},
	}

	r := NewResolver(f)
	macros, err := r.EffectiveMacros(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(macros) != 1 {
		t.Fatalf("expected 1 macro, got %d", len(macros))
	}
	if macros[0].Value != "child-value" {
		t.Fatalf("child should override parent, got %q", macros[0].Value)
	}
	if macros[0].Origin != "child" {
		t.Fatalf("origin = %q, want child", macros[0].Origin)
	}
}

func TestEffectiveConfigEmptySlices(t *testing.T) {
	f := &fakeStore{
		templates: map[uint64]model.Template{1: {TemplateID: 1, Name: "solo"}},
		links:     map[uint64][]model.TemplateLink{},
		macros:    map[uint64][]model.TemplateMacro{},
		items:     map[uint64][]model.Item{},
	}
	r := NewResolver(f)
	cfg, err := r.EffectiveConfig(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Parents == nil {
		t.Fatal("Parents should be non-nil (empty slice), got nil")
	}
	if cfg.Macros == nil {
		t.Fatal("Macros should be non-nil (empty slice), got nil")
	}
	if cfg.Items == nil {
		t.Fatal("Items should be non-nil (empty slice), got nil")
	}
	if cfg.Triggers == nil {
		t.Fatal("Triggers should be non-nil (empty slice), got nil")
	}
}

func TestEffectiveConfig(t *testing.T) {
	f := &fakeStore{
		templates: map[uint64]model.Template{
			1: {TemplateID: 1, Name: "parent"},
			2: {TemplateID: 2, Name: "child"},
		},
		links: map[uint64][]model.TemplateLink{
			2: {{TemplateID: 2, ParentTemplateID: 1}},
		},
		macros: map[uint64][]model.TemplateMacro{
			1: {{TemplateID: 1, Macro: "{$HOST}", Value: "web-01"}},
		},
		items: map[uint64][]model.Item{
			1: {{ItemID: 10, HostID: 0, Name: "CPU {$HOST}", Key: "system.cpu.util[{$HOST}]"}},
			2: {{ItemID: 20, HostID: 0, Key: "agent.ping"}},
		},
	}

	r := NewResolver(f)
	cfg, err := r.EffectiveConfig(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "child" {
		t.Fatalf("name = %q, want child", cfg.Name)
	}
	if len(cfg.Parents) != 1 || cfg.Parents[0] != "parent" {
		t.Fatalf("parents = %v", cfg.Parents)
	}
	if len(cfg.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(cfg.Items))
	}
	// Макрос {$HOST} раскрыт в key и name родительского элемента.
	if cfg.Items[0].Key != "system.cpu.util[web-01]" {
		t.Fatalf("item key not expanded: %q", cfg.Items[0].Key)
	}
	if cfg.Items[0].Name != "CPU web-01" {
		t.Fatalf("item name not expanded: %q", cfg.Items[0].Name)
	}
	// origin указывает на шаблон-источник.
	if cfg.Items[0].Origin != "parent" {
		t.Fatalf("item origin = %q, want parent", cfg.Items[0].Origin)
	}
	if cfg.Items[1].Origin != "child" {
		t.Fatalf("item origin = %q, want child", cfg.Items[1].Origin)
	}
}
