package lld

import (
	"context"
	"errors"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// Clock — инъекция времени для тестов.
type Clock func() time.Time

// store — минимальный контракт хранилища для движка LLD.
type store interface {
	ListItemsByHost(ctx context.Context, hostID uint64) ([]model.Item, error)
	GetLatestValue(ctx context.Context, itemID uint64) (string, error)
	CreateItem(ctx context.Context, it model.Item) (model.Item, error)
	UpdateItem(ctx context.Context, it model.Item) error
	DeleteItem(ctx context.Context, id uint64) error
	ListItemPrototypes(ctx context.Context, ruleID uint64) ([]model.ItemPrototype, error)
	ListTriggerPrototypes(ctx context.Context, ruleID uint64) ([]model.TriggerPrototype, error)
	ListLLDFilters(ctx context.Context, ruleID uint64) ([]model.LLDFilter, error)
	ListLLDOverrides(ctx context.Context, ruleID uint64) ([]model.LLDOverride, error)
	ListDiscoveredObjects(ctx context.Context, ruleID uint64) ([]model.DiscoveredObject, error)
	UpsertDiscoveredObject(ctx context.Context, o model.DiscoveredObject) (model.DiscoveredObject, error)
	UpdateDiscoveredObjectState(ctx context.Context, id uint64, state string) error
	CreateLLDRun(ctx context.Context, r model.LLDRun) (model.LLDRun, error)
	CreateTrigger(ctx context.Context, t model.Trigger) (model.Trigger, error)
	AddTriggerFunction(ctx context.Context, triggerID, itemID uint64, name string) error
}

// RunResult — итог одного запуска LLD.
type RunResult struct {
	Created int
	Updated int
	Stale   int
	Removed int
}

// Engine — движок low-level discovery.
type Engine struct {
	store store
	now   Clock
}

func NewEngine(st store) *Engine {
	return &Engine{store: st, now: time.Now}
}

// SetClock подменяет источник времени (для тестов).
func (e *Engine) SetClock(c Clock) { e.now = c }

// Run выполняет полный pipeline LLD для правила.
func (e *Engine) Run(ctx context.Context, rule model.LLDRule) (RunResult, error) {
	var res RunResult

	// 1. Найти discovery-элемент по ключу на хосте.
	items, err := e.store.ListItemsByHost(ctx, rule.HostID)
	if err != nil {
		return res, err
	}
	var discItem *model.Item
	for i := range items {
		if items[i].Key == rule.Key {
			discItem = &items[i]
			break
		}
	}
	if discItem == nil {
		return res, errors.New("discovery item not found")
	}

	// 2. Последнее значение discovery-элемента.
	raw, err := e.store.GetLatestValue(ctx, discItem.ItemID)
	if err != nil {
		return res, errors.New("no discovery data")
	}
	objects, err := ParseDiscoveryJSON(raw)
	if err != nil {
		return res, err
	}

	// 3. Фильтры.
	filters, err := e.store.ListLLDFilters(ctx, rule.LLDRuleID)
	if err != nil {
		return res, err
	}
	objects = applyFilters(objects, filters)

	// 4. Overrides.
	overrides, err := e.store.ListLLDOverrides(ctx, rule.LLDRuleID)
	if err != nil {
		return res, err
	}

	// 5. Материализация.
	prototypes, err := e.store.ListItemPrototypes(ctx, rule.LLDRuleID)
	if err != nil {
		return res, err
	}
	triggerProtos, err := e.store.ListTriggerPrototypes(ctx, rule.LLDRuleID)
	if err != nil {
		return res, err
	}

	seen := map[string]bool{}
	for _, obj := range objects {
		macros := ExtractMacros(obj)
		key := DiscoveryKey(macros)
		seen[key] = true

		// Upsert discovered object (идемпотентно).
		if _, err := e.store.UpsertDiscoveredObject(ctx, model.DiscoveredObject{
			LLDRuleID:    rule.LLDRuleID,
			DiscoveryKey: key,
			MacroValues:  macros,
		}); err != nil {
			return res, err
		}

		// Материализация items.
		for _, p := range prototypes {
			created, err := e.materializeItem(ctx, rule, p, macros, overrides, items)
			if err != nil {
				return res, err
			}
			if created {
				res.Created++
			} else {
				res.Updated++
			}
		}

		// Материализация triggers.
		for _, tp := range triggerProtos {
			if err := e.materializeTrigger(ctx, rule, tp, macros, items); err != nil {
				return res, err
			}
		}
	}

	// 6. Grace period: объекты, не увиденные в этом запуске.
	res.Stale, res.Removed, err = e.applyGracePeriod(ctx, rule, seen)
	if err != nil {
		return res, err
	}

	// 7. Записать run.
	_, _ = e.store.CreateLLDRun(ctx, model.LLDRun{
		LLDRuleID: rule.LLDRuleID,
		Created:   res.Created,
		Updated:   res.Updated,
		Stale:     res.Stale,
		Removed:   res.Removed,
	})

	return res, nil
}

// materializeItem создаёт или обновляет item из прототипа. Возвращает true, если создан.
func (e *Engine) materializeItem(ctx context.Context, rule model.LLDRule, p model.ItemPrototype, macros map[string]string, overrides []model.LLDOverride, existing []model.Item) (bool, error) {
	key := Expand(p.Key, macros)
	name := Expand(p.Name, macros)
	delay := p.Delay
	if d := overrideDelay(macros, overrides); d != "" {
		delay = d
	}

	params := map[string]any{
		"_lld_rule_id":       rule.LLDRuleID,
		"_lld_discovery_key": DiscoveryKey(macros),
	}

	// Найти существующий item по ключу.
	for i := range existing {
		if existing[i].Key == key {
			it := existing[i]
			it.Name = name
			it.ValueType = p.ValueType
			it.Delay = delay
			it.Units = p.Units
			it.History = p.History
			it.Trends = p.Trends
			it.Params = params
			if err := e.store.UpdateItem(ctx, it); err != nil {
				return false, err
			}
			return false, nil
		}
	}

	// Создать новый item.
	itemType := p.Type
	if itemType == 0 {
		itemType = model.ItemTypeAgent
	}
	_, err := e.store.CreateItem(ctx, model.Item{
		HostID:    rule.HostID,
		Name:      name,
		Key:       key,
		Type:      itemType,
		ValueType: p.ValueType,
		Delay:     delay,
		History:   p.History,
		Trends:    p.Trends,
		Units:     p.Units,
		Status:    0,
		Params:    params,
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// materializeTrigger создаёт триггер из прототипа и связывает с item.
func (e *Engine) materializeTrigger(ctx context.Context, rule model.LLDRule, tp model.TriggerPrototype, macros map[string]string, existing []model.Item) error {
	expr := Expand(tp.Expression, macros)
	name := Expand(tp.Name, macros)

	// Найти item по ключу из выражения (для связывания через functions).
	itemKey := extractItemKey(expr)
	var target *model.Item
	for i := range existing {
		if existing[i].Key == itemKey {
			target = &existing[i]
			break
		}
	}

	tr, err := e.store.CreateTrigger(ctx, model.Trigger{
		Description: name,
		Expression:  expr,
		Priority:    tp.Priority,
		Status:      0,
	})
	if err != nil {
		return err
	}
	if target != nil {
		_ = e.store.AddTriggerFunction(ctx, tr.TriggerID, target.ItemID, "last")
	}
	return nil
}

// applyGracePeriod помечает отсутствующие объекты stale/removed и удаляет их items.
func (e *Engine) applyGracePeriod(ctx context.Context, rule model.LLDRule, seen map[string]bool) (stale, removed int, err error) {
	objects, err := e.store.ListDiscoveredObjects(ctx, rule.LLDRuleID)
	if err != nil {
		return 0, 0, err
	}
	now := e.now()
	for _, o := range objects {
		if seen[o.DiscoveryKey] {
			continue
		}
		switch o.State {
		case "active":
			if err := e.store.UpdateDiscoveredObjectState(ctx, o.ID, "stale"); err != nil {
				return stale, removed, err
			}
			stale++
		case "stale":
			if now.Sub(o.LastSeen) >= time.Duration(rule.GracePeriod)*time.Second {
				if err := e.store.UpdateDiscoveredObjectState(ctx, o.ID, "removed"); err != nil {
					return stale, removed, err
				}
				if err := e.deleteMaterializedItems(ctx, rule, o.DiscoveryKey); err != nil {
					return stale, removed, err
				}
				removed++
			}
		}
	}
	return stale, removed, nil
}

// deleteMaterializedItems удаляет items, созданные LLD для discovery_key.
func (e *Engine) deleteMaterializedItems(ctx context.Context, rule model.LLDRule, discoveryKey string) error {
	items, err := e.store.ListItemsByHost(ctx, rule.HostID)
	if err != nil {
		return err
	}
	for _, it := range items {
		if dk, _ := it.Params["_lld_discovery_key"].(string); dk == discoveryKey {
			if err := e.store.DeleteItem(ctx, it.ItemID); err != nil {
				return err
			}
		}
	}
	return nil
}

// extractItemKey извлекает ключ элемента из выражения {host:key.function()}.
func extractItemKey(expr string) string {
	open := strings.IndexByte(expr, '{')
	if open < 0 {
		return ""
	}
	closeIdx := strings.IndexByte(expr[open:], '}')
	if closeIdx < 0 {
		return ""
	}
	content := expr[open+1 : open+closeIdx]
	colon := strings.IndexByte(content, ':')
	if colon < 0 {
		return ""
	}
	rest := content[colon+1:]
	dot := strings.LastIndexByte(rest, '.')
	if dot < 0 {
		return rest
	}
	return rest[:dot]
}
