// Package retention разрешает эффективную политику хранения для элемента данных.
package retention

import "omny.dev/server/internal/model"

// ScopeType — типы областей привязки политики.
const (
	ScopeGlobal = "global"
	ScopeGroup  = "group"
	ScopeItem   = "item"
)

// Resolve возвращает эффективную политику для элемента с учётом его групп и
// область (scope), из которой политика пришла.
// Приоритет: item > group > global. Возвращает false, если политика не найдена.
func Resolve(policies map[uint64]model.RetentionPolicy, bindings []model.RetentionBinding, itemID uint64, groupIDs []uint64) (model.RetentionPolicy, string, bool) {
	// 1. item scope.
	for _, b := range bindings {
		if b.ScopeType == ScopeItem && b.ScopeID != nil && *b.ScopeID == itemID {
			if p, ok := policies[b.PolicyID]; ok {
				return p, ScopeItem, true
			}
		}
	}
	// 2. group scope (первая совпавшая группа).
	for _, gid := range groupIDs {
		for _, b := range bindings {
			if b.ScopeType == ScopeGroup && b.ScopeID != nil && *b.ScopeID == gid {
				if p, ok := policies[b.PolicyID]; ok {
					return p, ScopeGroup, true
				}
			}
		}
	}
	// 3. global scope.
	for _, b := range bindings {
		if b.ScopeType == ScopeGlobal {
			if p, ok := policies[b.PolicyID]; ok {
				return p, ScopeGlobal, true
			}
		}
	}
	return model.RetentionPolicy{}, "", false
}
