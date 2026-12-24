package alerting

import (
	"strconv"
	"strings"

	"omny.dev/server/internal/model"
)

// Типы условий действия.
const (
	CondSeverity = 0 // значение — число severity
	CondName     = 1 // значение — подстрока/точное имя проблемы
	CondHost     = 2 // значение — подстрока/точное имя хоста
)

// Операторы сравнения.
const (
	OpEqual    = 0
	OpNotEqual = 1
	OpContains = 2
	OpGTE      = 3
	OpLTE      = 4
)

// EventContext — нормализованный контекст события для сопоставления условий.
type EventContext struct {
	EventID   uint64
	Severity  int
	Name      string
	HostName  string
	ItemID    uint64
	HostID    uint64
	TriggerID uint64
	Tags      map[string]string
}

// MatchConditions возвращает true, если все условия выполняются для события.
func MatchConditions(conds []model.ActionCondition, ev EventContext) bool {
	matched, err := evaluateConditions(conds, ev)
	return err == nil && matched
}

// Одного несовпадения достаточно, чтобы исключить действие даже при
// ошибке в другом условии. Порядок условий в БД не влияет на решение.
func evaluateConditions(conds []model.ActionCondition, ev EventContext) (bool, error) {
	var invalid error
	for _, c := range conds {
		matched, err := matchCondition(c, ev)
		if err != nil {
			invalid = err
			continue
		}
		if !matched {
			return false, nil
		}
	}
	return invalid == nil, invalid
}

func matchCondition(c model.ActionCondition, ev EventContext) (bool, error) {
	switch c.ConditionType {
	case CondSeverity:
		sev, err := strconv.Atoi(strings.TrimSpace(c.Value))
		if err != nil {
			return false, model.ErrInvalidRule
		}
		return compareInt(ev.Severity, c.Operator, sev)
	case CondName:
		return compareString(ev.Name, c.Operator, c.Value)
	case CondHost:
		matched, err := compareString(ev.HostName, c.Operator, c.Value)
		return matched && strings.TrimSpace(ev.HostName) != "", err
	default:
		return false, model.ErrInvalidRule
	}
}

func compareInt(actual, op, expected int) (bool, error) {
	switch op {
	case OpEqual:
		return actual == expected, nil
	case OpNotEqual:
		return actual != expected, nil
	case OpGTE:
		return actual >= expected, nil
	case OpLTE:
		return actual <= expected, nil
	default:
		return false, model.ErrInvalidRule
	}
}

func compareString(actual string, op int, expected string) (bool, error) {
	switch op {
	case OpEqual:
		return actual == expected, nil
	case OpNotEqual:
		return actual != expected, nil
	case OpContains:
		return strings.Contains(actual, expected), nil
	default:
		return false, model.ErrInvalidRule
	}
}

// matchSuppression проверяет правило подавления против события.
// Учитываются jsonb-условия (severity_min/name_contains/host_contains) и явные
// поля item_id/host_id/trigger_id/tag_key/tag_value/active_until.
func matchSuppression(s model.EventSuppression, ev EventContext, now int64) bool {
	if s.Status != 0 || s.ActiveUntil > 0 && now > s.ActiveUntil {
		return false
	}
	cond := s.Conditions
	if len(cond) == 0 && s.ItemID == nil && s.HostID == nil && s.TriggerID == nil && s.TagKey == nil && s.ActiveUntil == 0 {
		return false
	}
	if v, ok := cond["severity_min"].(float64); ok {
		if ev.Severity < int(v) {
			return false
		}
	}
	if v, ok := cond["name_contains"].(string); ok {
		if !strings.Contains(ev.Name, v) {
			return false
		}
	}
	if v, ok := cond["host_contains"].(string); ok {
		if strings.TrimSpace(ev.HostName) == "" || !strings.Contains(ev.HostName, v) {
			return false
		}
	}
	if s.ItemID != nil && ev.ItemID != *s.ItemID {
		return false
	}
	if s.HostID != nil && ev.HostID != *s.HostID {
		return false
	}
	if s.TriggerID != nil && ev.TriggerID != *s.TriggerID {
		return false
	}
	if s.TagKey != nil {
		v, ok := ev.Tags[*s.TagKey]
		if !ok {
			return false
		}
		if s.TagValue != nil && v != *s.TagValue {
			return false
		}
	}
	return true
}
