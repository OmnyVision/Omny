package preproc

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/PaesslerAG/jsonpath"
)

// jsonPathExtract извлекает значение из JSON по JSONPath-выражению (например, "$.data.cpu").
func jsonPathExtract(path, value string) (string, error) {
	var data any
	if err := json.Unmarshal([]byte(value), &data); err != nil {
		return "", fmt.Errorf("jsonpath: invalid json: %w", err)
	}
	res, err := jsonpath.Get(path, data)
	if err != nil {
		return "", fmt.Errorf("jsonpath: %w", err)
	}
	return scalarToString(res), nil
}

// scalarToString приводит скалярный результат извлечения к строке.
func scalarToString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'f', -1, 32)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	case json.Number:
		return t.String()
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(b)
	}
}
