package lld

import (
	"context"
	"errors"
	"time"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger/expression"
)

// Clock — инъекция времени для тестов.
type Clock func() time.Time

// store — минимальный контракт хранилища для движка LLD.
type store interface {
	ListItemsByHost(ctx context.Context, hostID uint64) ([]model.Item, error)
	GetLatestValue(ctx context.Context, itemID uint64) (string, error)
	UpsertDiscoveredItem(ctx context.Context, owner model.DiscoveredObject, it model.Item) (bool, error)
	ListItemPrototypes(ctx context.Context, ruleID uint64) ([]model.ItemPrototype, error)
	ListTriggerPrototypes(ctx context.Context, ruleID uint64) ([]model.TriggerPrototype, error)
	ListLLDFilters(ctx context.Context, ruleID uint64) ([]model.LLDFilter, error)
	ListLLDOverrides(ctx context.Context, ruleID uint64) ([]model.LLDOverride, error)
	ListDiscoveredObjects(ctx context.Context, ruleID uint64) ([]model.DiscoveredObject, error)
	UpsertDiscoveredObject(ctx context.Context, o model.DiscoveredObject) (model.DiscoveredObject, error)
	UpdateDiscoveredObjectState(ctx context.Context, object model.DiscoveredObject, state string) (bool, error)
	CreateLLDRun(ctx context.Context, r model.LLDRun) (model.LLDRun, error)
	UpsertDiscoveredTrigger(ctx context.Context, objectID uint64, prototype model.TriggerPrototype, t model.Trigger) error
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
		discovered, err := e.store.UpsertDiscoveredObject(ctx, model.DiscoveredObject{
			LLDRuleID:    rule.LLDRuleID,
			DiscoveryKey: key,
			MacroValues:  macros,
		})
		if err != nil {
			return res, err
		}

		// Материализация items.
		for _, p := range prototypes {
			created, err := e.materializeItem(ctx, rule.HostID, discovered, p, overrides)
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
			if err := e.materializeTrigger(ctx, discovered.ID, tp, macros); err != nil {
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
func (e *Engine) materializeItem(ctx context.Context, hostID uint64, owner model.DiscoveredObject, p model.ItemPrototype, overrides []model.LLDOverride) (bool, error) {
	macros := owner.MacroValues
	key := Expand(p.Key, macros)
	name := Expand(p.Name, macros)
	delay := p.Delay
	if d := overrideDelay(macros, overrides); d != "" {
		delay = d
	}

	itemType := p.Type
	if itemType == 0 {
		itemType = model.ItemTypeAgent
	}
	return e.store.UpsertDiscoveredItem(ctx, owner, model.Item{
		HostID:    hostID,
		Name:      name,
		Key:       key,
		Type:      itemType,
		ValueType: p.ValueType,
		Delay:     delay,
		History:   p.History,
		Trends:    p.Trends,
		Units:     p.Units,
	})
}

// materializeTrigger создаёт триггер из прототипа и связывает с item.
func (e *Engine) materializeTrigger(ctx context.Context, objectID uint64, tp model.TriggerPrototype, macros map[string]string) error {
	expr := Expand(tp.Expression, macros)
	if _, err := expression.Parse(expr); err != nil {
		return err
	}
	return e.store.UpsertDiscoveredTrigger(ctx, objectID, tp, model.Trigger{Description: Expand(tp.Name, macros), Expression: expr, Priority: tp.Priority})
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
		var next string
		switch {
		case o.State == "active":
			next = "stale"
		case o.State == "stale" && now.Sub(o.LastSeen) >= time.Duration(rule.GracePeriod)*time.Second:
			next = "removed"
		default:
			continue
		}
		changed, err := e.store.UpdateDiscoveredObjectState(ctx, o, next)
		if err != nil {
			return stale, removed, err
		}
		if changed {
			if next == "stale" {
				stale++
			} else {
				removed++
			}
		}
	}
	return stale, removed, nil
}
