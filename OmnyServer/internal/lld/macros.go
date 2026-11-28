// Package lld реализует low-level discovery: извлечение макросов, фильтры,
// overrides, материализацию и grace period.
package lld

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

var macroRe = regexp.MustCompile(`\{#[^{}]+\}`)

// Expand заменяет макросы {#NAME} значениями из m.
func Expand(s string, m map[string]string) string {
	return macroRe.ReplaceAllStringFunc(s, func(match string) string {
		if v, ok := m[match]; ok {
			return v
		}
		return match
	})
}

// ExtractMacros возвращает макросы {#...} из объекта (ключи, начинающиеся с {#).
func ExtractMacros(obj map[string]string) map[string]string {
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		if strings.HasPrefix(k, "{#") && strings.HasSuffix(k, "}") {
			out[k] = v
		}
	}
	return out
}

// DiscoveryKey возвращает детерминированный ключ объекта по его макросам.
func DiscoveryKey(macroValues map[string]string) string {
	keys := make([]string, 0, len(macroValues))
	for k := range macroValues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(macroValues[k])
		sb.WriteByte(';')
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// ParseDiscoveryJSON разбирает значение discovery-элемента в массив объектов.
// Принимает как массив объектов, так и одиночный объект.
func ParseDiscoveryJSON(raw string) ([]map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var arr []map[string]string
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		return arr, nil
	}
	var single map[string]string
	if err := json.Unmarshal([]byte(raw), &single); err == nil {
		return []map[string]string{single}, nil
	}
	return nil, errInvalidJSON
}

var errInvalidJSON = &jsonError{}

type jsonError struct{}

func (e *jsonError) Error() string { return "invalid discovery JSON" }
