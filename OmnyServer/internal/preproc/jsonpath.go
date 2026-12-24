package preproc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/PaesslerAG/gval"
	"github.com/PaesslerAG/jsonpath"
)

// JSONPath compares filter operands by Go type. Use the same representation
// for literals and document values, retaining large integers as json.Number.
var jsonPathLanguage = gval.NewLanguage(jsonpath.Language(),
	gval.PrefixExtension(scanner.Int, func(_ context.Context, p *gval.Parser) (gval.Evaluable, error) {
		v, err := pathNumber(json.Number(p.TokenText()))
		if err != nil {
			return nil, err
		}
		return p.Const(v), nil
	}),
	gval.PrefixOperator("-", func(_ context.Context, v any) (any, error) {
		if n, ok := v.(json.Number); ok {
			if positive, negative := strings.CutPrefix(n.String(), "-"); negative {
				return json.Number(positive), nil
			}
			return json.Number("-" + n.String()), nil
		}
		f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		if err != nil {
			return nil, fmt.Errorf("jsonpath: negate: %w", err)
		}
		return -f, nil
	}),
)

func pathNumber(n json.Number) (any, error) {
	if !strings.ContainsAny(n.String(), ".eE") {
		if i, err := n.Int64(); err != nil || i >= 1<<53 || i <= -(1<<53) {
			return n, nil
		}
	}
	return n.Float64()
}

func normalizePathNumbers(value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		return pathNumber(v)
	case []any:
		for i, element := range v {
			n, err := normalizePathNumbers(element)
			if err != nil {
				return nil, err
			}
			v[i] = n
		}
	case map[string]any:
		for k, element := range v {
			n, err := normalizePathNumbers(element)
			if err != nil {
				return nil, err
			}
			v[k] = n
		}
	}
	return value, nil
}

func jsonPathExtract(path, value string) (string, error) {
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var data any
	if err := decoder.Decode(&data); err != nil {
		return "", fmt.Errorf("jsonpath: invalid json: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "", fmt.Errorf("jsonpath: trailing data")
	}
	data, err := normalizePathNumbers(data)
	if err != nil {
		return "", fmt.Errorf("jsonpath: invalid number: %w", err)
	}
	res, err := jsonPathLanguage.Evaluate(path, data)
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
