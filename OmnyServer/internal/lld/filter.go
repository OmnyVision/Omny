package lld

import (
	"regexp"
	"strings"

	"omny.dev/server/internal/model"
)

// applyFilters отфильтровывает объекты по правилам (все фильтры должны совпасть).
func applyFilters(objects []map[string]string, filters []model.LLDFilter) []map[string]string {
	if len(filters) == 0 {
		return objects
	}
	out := make([]map[string]string, 0, len(objects))
	for _, obj := range objects {
		if matchFilters(obj, filters) {
			out = append(out, obj)
		}
	}
	return out
}

func matchFilters(obj map[string]string, filters []model.LLDFilter) bool {
	for _, f := range filters {
		if !matchFilter(obj, f) {
			return false
		}
	}
	return true
}

func matchFilter(obj map[string]string, f model.LLDFilter) bool {
	val, exists := obj[f.Macro]
	switch f.Operator {
	case "exists":
		return exists
	case "not_exists":
		return !exists
	case "matches":
		if !exists {
			return false
		}
		re, err := regexp.Compile(f.Pattern)
		if err != nil {
			return false
		}
		return re.MatchString(val)
	case "not_matches":
		if !exists {
			return true
		}
		re, err := regexp.Compile(f.Pattern)
		if err != nil {
			return true
		}
		return !re.MatchString(val)
	default:
		return false
	}
}

// matchOverrideCondition проверяет условие override против объекта.
func matchOverrideCondition(obj map[string]string, cond map[string]any) bool {
	if len(cond) == 0 {
		return true
	}
	macro, _ := cond["macro"].(string)
	op, _ := cond["operator"].(string)
	pattern, _ := cond["pattern"].(string)
	val, exists := obj[macro]
	switch op {
	case "exists":
		return exists
	case "not_exists":
		return !exists
	case "matches":
		if !exists {
			return false
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return false
		}
		return re.MatchString(val)
	case "not_matches":
		if !exists {
			return true
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return true
		}
		return !re.MatchString(val)
	default:
		return false
	}
}

// applyOverrides применяет операции override к объекту (возвращает копию с
// переопределёнными параметрами). Операция: {"set": {"delay": "120", ...}}.
func applyOverrides(obj map[string]string, overrides []model.LLDOverride) map[string]string {
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		out[k] = v
	}
	for _, o := range overrides {
		if !matchOverrideCondition(obj, o.Condition) {
			continue
		}
		if set, ok := o.Operation["set"].(map[string]any); ok {
			for k, v := range set {
				if s, ok := v.(string); ok {
					out[k] = s
				}
			}
		}
	}
	return out
}

// overrideDelay возвращает переопределённый delay для объекта (или пустую строку).
func overrideDelay(obj map[string]string, overrides []model.LLDOverride) string {
	for _, o := range overrides {
		if !matchOverrideCondition(obj, o.Condition) {
			continue
		}
		if set, ok := o.Operation["set"].(map[string]any); ok {
			if d, ok := set["delay"].(string); ok {
				return d
			}
		}
	}
	return ""
}

// contains проверяет вхождение строки (для тестов).
func contains(s, sub string) bool {
	return strings.Contains(s, sub)
}
