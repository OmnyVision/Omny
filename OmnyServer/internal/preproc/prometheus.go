package preproc

import (
	"errors"
	"fmt"
	"strings"
)

// prometheusExtract извлекает значение метрики из текстового формата Prometheus.
// params — имя метрики или селектор вида "metric{label=\"value\"}".
func prometheusExtract(params, value string) (string, error) {
	name, selector := parsePromSelector(params)
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		metricName, metricLabels, val, err := parsePromLine(line)
		if err != nil {
			continue
		}
		if metricName != name {
			continue
		}
		if !labelsMatch(selector, metricLabels) {
			continue
		}
		return val, nil
	}
	return "", fmt.Errorf("prometheus: no match for %q", params)
}

// parsePromSelector разбирает селектор метрики на имя и набор меток.
func parsePromSelector(params string) (name string, labels map[string]string) {
	params = strings.TrimSpace(params)
	open := strings.IndexByte(params, '{')
	if open < 0 {
		return params, nil
	}
	name = strings.TrimSpace(params[:open])
	close := strings.IndexByte(params[open:], '}')
	if close < 0 {
		return params, nil
	}
	close += open
	return name, parsePromLabels(params[open+1 : close])
}

// parsePromLine разбирает строку "name{labels} value [timestamp]".
func parsePromLine(line string) (name string, labels map[string]string, val string, err error) {
	open := strings.IndexByte(line, '{')
	var namePart, rest string
	if open >= 0 {
		namePart = line[:open]
		close := strings.IndexByte(line[open:], '}')
		if close < 0 {
			return "", nil, "", errors.New("unterminated label set")
		}
		close += open
		labels = parsePromLabels(line[open+1 : close])
		rest = line[close+1:]
	} else {
		space := strings.IndexAny(line, " \t")
		if space < 0 {
			return "", nil, "", errors.New("missing value")
		}
		namePart = line[:space]
		rest = line[space:]
	}
	name = strings.TrimSpace(namePart)
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, "", errors.New("missing value")
	}
	return name, labels, fields[0], nil
}

// parsePromLabels разбирает "label1=\"v1\",label2=\"v2\"" в map.
func parsePromLabels(s string) map[string]string {
	m := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.Trim(strings.TrimSpace(kv[1]), "\"")
		m[k] = v
	}
	return m
}

// labelsMatch проверяет, что все метки селектора присутствуют в метрике.
func labelsMatch(selector, metric map[string]string) bool {
	for k, v := range selector {
		if metric[k] != v {
			return false
		}
	}
	return true
}
