package alerting

import (
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// ParseTimePeriodEntries извлекает записи расписания из config timeperiod.
// Ожидается config: {"periods": [{"day_of_week": -1, "start": "09:00", "end": "18:00"}]}.
func ParseTimePeriodEntries(cfg map[string]any) []model.TimePeriodEntry {
	raw, ok := cfg["periods"].([]any)
	if !ok {
		return nil
	}
	var out []model.TimePeriodEntry
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		e := model.TimePeriodEntry{DayOfWeek: -1}
		if v, ok := m["day_of_week"].(float64); ok {
			e.DayOfWeek = int(v)
		}
		if v, ok := m["start"].(string); ok {
			e.StartTime = v
		}
		if v, ok := m["end"].(string); ok {
			e.EndTime = v
		}
		out = append(out, e)
	}
	return out
}

// TimePeriodIsActive возвращает true, если сейчас действует расписание.
func TimePeriodIsActive(entries []model.TimePeriodEntry, now time.Time) bool {
	for _, e := range entries {
		if e.DayOfWeek != -1 && int(now.Weekday()) != e.DayOfWeek {
			continue
		}
		start, err1 := parseClock(e.StartTime)
		end, err2 := parseClock(e.EndTime)
		if err1 != nil || err2 != nil {
			continue
		}
		cur := now.Hour()*60 + now.Minute()
		if start <= end {
			// Обычный интервал в пределах суток.
			if cur >= start && cur < end {
				return true
			}
		} else {
			// Пересечение полуночи: start > end.
			if cur >= start || cur < end {
				return true
			}
		}
	}
	return false
}

// parseClock разбирает "HH:MM" в минуты от полуночи.
func parseClock(s string) (int, error) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, strconv.ErrSyntax
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, err
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, err
	}
	if h < 0 || h > 24 || m < 0 || m > 59 || h == 24 && m != 0 {
		return 0, strconv.ErrSyntax
	}
	return h*60 + m, nil
}
