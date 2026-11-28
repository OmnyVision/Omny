package logtail

import (
	"regexp"
	"strings"
)

var severityPatterns = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`(?i)\bCRIT`), "CRIT"},
	{regexp.MustCompile(`(?i)\b(ERROR|ERR|FAILED|FAILURE)\b`), "ERROR"},
	{regexp.MustCompile(`(?i)\b(WARN|WARNING)\b`), "WARN"},
	{regexp.MustCompile(`(?i)\b(DEBUG|TRACE)\b`), "DEBUG"},
}

// DetectSeverity определяет severity строки лога по ключевым словам.
func DetectSeverity(line string) string {
	for _, p := range severityPatterns {
		if p.re.MatchString(line) {
			return p.name
		}
	}
	return "INFO"
}

// NormalizeSeverity приводит severity к известному набору (иначе INFO).
func NormalizeSeverity(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "CRIT", "FATAL", "PANIC":
		return "CRIT"
	case "ERROR", "ERR":
		return "ERROR"
	case "WARN", "WARNING":
		return "WARN"
	case "DEBUG", "TRACE":
		return "DEBUG"
	case "INFO":
		return "INFO"
	default:
		return "INFO"
	}
}
