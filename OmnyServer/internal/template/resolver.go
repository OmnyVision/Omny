package template

import (
	"context"
	"fmt"
	"sort"

	"omny.dev/server/internal/model"
)

// storeReader — минимальный контракт хранилища, нужный резолверу (тестируемо).
type storeReader interface {
	GetTemplate(ctx context.Context, id uint64) (model.Template, error)
	ListTemplateLinks(ctx context.Context, templateID uint64) ([]model.TemplateLink, error)
	ListTemplateMacros(ctx context.Context, templateID uint64) ([]model.TemplateMacro, error)
	ListItemsByTemplate(ctx context.Context, templateID uint64) ([]model.Item, error)
	ListTriggersByTemplate(ctx context.Context, templateID uint64) ([]model.Trigger, error)
}

// Resolver вычисляет итоговую конфигурацию шаблона с учётом наследования.
type Resolver struct {
	store storeReader
}

func NewResolver(st storeReader) *Resolver {
	return &Resolver{store: st}
}

// EffectiveConfig возвращает итоговые макросы и элементы шаблона после наследования.
func (r *Resolver) EffectiveConfig(ctx context.Context, templateID uint64) (model.EffectiveConfig, error) {
	chain, err := r.inheritanceChain(ctx, templateID)
	if err != nil {
		return model.EffectiveConfig{}, err
	}

	cfg := model.EffectiveConfig{TemplateID: templateID, Parents: []string{}}
	for _, t := range chain {
		cfg.Name = t.Name // последний (сам шаблон) перезапишет имя
		if t.TemplateID != templateID {
			cfg.Parents = append(cfg.Parents, t.Name)
		}
	}

	macros, err := r.EffectiveMacros(ctx, templateID)
	if err != nil {
		return model.EffectiveConfig{}, err
	}
	cfg.Macros = macros

	items, err := r.EffectiveItems(ctx, templateID)
	if err != nil {
		return model.EffectiveConfig{}, err
	}
	// Раскрываем макросы в name/key элемента.
	lookup := map[string]string{}
	for _, m := range macros {
		lookup[m.Macro] = m.Value
	}
	for i := range items {
		items[i].Name = Expand(items[i].Name, lookup)
		items[i].Key = Expand(items[i].Key, lookup)
	}
	cfg.Items = items

	triggers, err := r.EffectiveTriggers(ctx, templateID)
	if err != nil {
		return model.EffectiveConfig{}, err
	}
	for i := range triggers {
		triggers[i].Description = Expand(triggers[i].Description, lookup)
		triggers[i].Expression = Expand(triggers[i].Expression, lookup)
	}
	cfg.Triggers = triggers

	return cfg, nil
}

// EffectiveMacros возвращает раскрытые макросы с приоритетом: parent → child.
func (r *Resolver) EffectiveMacros(ctx context.Context, templateID uint64) ([]model.EffectiveMacro, error) {
	chain, err := r.inheritanceChain(ctx, templateID)
	if err != nil {
		return nil, err
	}

	merged := map[string]model.EffectiveMacro{}
	for _, t := range chain {
		macros, err := r.store.ListTemplateMacros(ctx, t.TemplateID)
		if err != nil {
			return nil, err
		}
		for _, m := range macros {
			merged[m.Macro] = model.EffectiveMacro{Macro: m.Macro, Value: m.Value, Origin: t.Name}
		}
	}

	out := make([]model.EffectiveMacro, 0, len(merged))
	for _, m := range merged {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Macro < out[j].Macro })
	return out, nil
}

// EffectiveTriggers возвращает триггеры шаблона и его предков (дедуплицированные).
func (r *Resolver) EffectiveTriggers(ctx context.Context, templateID uint64) ([]model.Trigger, error) {
	chain, err := r.inheritanceChain(ctx, templateID)
	if err != nil {
		return nil, err
	}

	out := []model.Trigger{}
	seen := map[uint64]bool{}
	for _, t := range chain {
		triggers, err := r.store.ListTriggersByTemplate(ctx, t.TemplateID)
		if err != nil {
			return nil, err
		}
		for _, tr := range triggers {
			if seen[tr.TriggerID] {
				continue
			}
			seen[tr.TriggerID] = true
			out = append(out, tr)
		}
	}
	return out, nil
}

// EffectiveItems возвращает элементы шаблона и его предков (дедуплицированные).
func (r *Resolver) EffectiveItems(ctx context.Context, templateID uint64) ([]model.Item, error) {
	chain, err := r.inheritanceChain(ctx, templateID)
	if err != nil {
		return nil, err
	}

	out := []model.Item{}
	seen := map[uint64]bool{}
	for _, t := range chain {
		items, err := r.store.ListItemsByTemplate(ctx, t.TemplateID)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if seen[it.ItemID] {
				continue
			}
			seen[it.ItemID] = true
			it.Origin = t.Name
			out = append(out, it)
		}
	}
	return out, nil
}

// inheritanceChain возвращает цепочку наследования в порядке parent → child → self.
// Обнаружение циклов: при повторном входе в уже посещаемый узел возвращается ошибка.
func (r *Resolver) inheritanceChain(ctx context.Context, templateID uint64) ([]model.Template, error) {
	visited := map[uint64]bool{}
	visiting := map[uint64]bool{}
	var chain []model.Template

	var dfs func(id uint64) error
	dfs = func(id uint64) error {
		if visiting[id] {
			return fmt.Errorf("template inheritance cycle detected at template %d", id)
		}
		if visited[id] {
			return nil
		}
		visiting[id] = true
		defer delete(visiting, id)
		visited[id] = true

		t, err := r.store.GetTemplate(ctx, id)
		if err != nil {
			return err
		}
		links, err := r.store.ListTemplateLinks(ctx, id)
		if err != nil {
			return err
		}
		for _, l := range links {
			if err := dfs(l.ParentTemplateID); err != nil {
				return err
			}
		}
		chain = append(chain, t)
		return nil
	}

	if err := dfs(templateID); err != nil {
		return nil, err
	}
	return chain, nil
}
