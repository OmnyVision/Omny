// Package monitoring вычисляет состояние freshness/availability хостов.
package monitoring

import (
	"strconv"
	"strings"
	"time"

	"omny.dev/server/internal/model"
)

// Пороги freshness (относительно expected interval).
const (
	freshFactor = 1.5
	lateFactor  = 3.0
)

// ParseDelaySeconds разбирает строку задержки ("30", "60s", "5m", "1h") в секунды.
// Пустая строка или ошибка парсинга дают 60 секунд.
func ParseDelaySeconds(delay string) int64 {
	delay = strings.TrimSpace(delay)
	if delay == "" {
		return 60
	}
	// Простое число — секунды.
	if n, err := strconv.ParseInt(delay, 10, 64); err == nil {
		return n
	}
	// Формат с суффиксом: 30s, 5m, 1h, 1d.
	unit := delay[len(delay)-1]
	num, err := strconv.ParseInt(strings.TrimSuffix(delay, string(unit)), 10, 64)
	if err != nil {
		return 60
	}
	switch unit {
	case 's':
		return num
	case 'm':
		return num * 60
	case 'h':
		return num * 3600
	case 'd':
		return num * 86400
	default:
		return 60
	}
}

// Compute принимает список элементов с их состоянием и возвращает сводку по хостам.
func Compute(now int64, items []model.ItemWithState) map[uint64]*model.HostMonitoring {
	result := make(map[uint64]*model.HostMonitoring)

	type agg struct {
		lastReceived int64
		maxInterval  int64
		hasData      bool
		expected     int
		received     int
		stale        int
	}
	perHost := make(map[uint64]*agg)

	for _, it := range items {
		h := perHost[it.HostID]
		if h == nil {
			h = &agg{}
			perHost[it.HostID] = h
		}
		interval := ParseDelaySeconds(it.Delay)
		if interval > h.maxInterval {
			h.maxInterval = interval
		}
		if it.Status == 0 {
			h.expected++
			if it.LastClock > 0 {
				h.received++
				if age := now - it.LastClock; age > int64(float64(interval)*lateFactor) {
					h.stale++
				}
			}
		}
		if it.LastClock > 0 {
			h.hasData = true
			if it.LastClock > h.lastReceived {
				h.lastReceived = it.LastClock
			}
		}
	}

	for hostID, a := range perHost {
		m := &model.HostMonitoring{
			HostID:           hostID,
			LastReceivedAt:   a.lastReceived,
			ExpectedInterval: a.maxInterval,
			ExpectedMetrics:  a.expected,
			ReceivedMetrics:  a.received,
			StaleMetrics:     a.stale,
		}
		m.MissingMetrics = a.expected - a.received
		if m.MissingMetrics < 0 {
			m.MissingMetrics = 0
		}

		if a.expected == 0 {
			m.Freshness = "disabled"
			m.Availability = "disabled"
			result[hostID] = m
			continue
		}

		if !a.hasData {
			m.Freshness = "never_received"
			m.Availability = "unknown"
			result[hostID] = m
			continue
		}

		age := now - a.lastReceived
		if age < 0 {
			age = 0
		}
		m.FreshnessAge = age
		if a.maxInterval <= 0 {
			a.maxInterval = 60
		}

		switch {
		case float64(age) <= float64(a.maxInterval)*freshFactor:
			m.Freshness = "fresh"
		case float64(age) <= float64(a.maxInterval)*lateFactor:
			m.Freshness = "late"
		default:
			m.Freshness = "stale"
		}

		// Availability: degraded если данные stale, unavailable если очень старые (>10x).
		switch {
		case age <= int64(float64(a.maxInterval)*lateFactor):
			m.Availability = "available"
		case age <= int64(float64(a.maxInterval)*10):
			m.Availability = "degraded"
		default:
			m.Availability = "unavailable"
		}

		result[hostID] = m
	}
	return result
}

// BuildSummary агрегирует состояния хостов в сводку по fleet.
func BuildSummary(hosts []model.Host, monitoring map[uint64]*model.HostMonitoring, openProblems int) model.FleetSummary {
	s := model.FleetSummary{
		GeneratedAt:  time.Now().Unix(),
		OpenProblems: openProblems,
	}

	var lastIngest int64
	for _, h := range hosts {
		s.TotalHosts++
		if h.Status != 0 {
			s.DisabledHosts++
			continue
		}
		m := monitoring[h.HostID]
		if m == nil {
			s.NeverReceivedHosts++
			s.UnavailableHosts++
			continue
		}
		switch m.Freshness {
		case "fresh":
			s.FreshHosts++
		case "late":
			s.LateHosts++
		case "stale":
			s.StaleHosts++
		case "never_received":
			s.NeverReceivedHosts++
		}
		switch m.Availability {
		case "available":
			s.AvailableHosts++
		case "degraded":
			s.DegradedHosts++
		case "unavailable":
			s.UnavailableHosts++
			// "unknown" (нет данных) не имеет отдельного счётчика availability.
		}
		if m.LastReceivedAt > lastIngest {
			lastIngest = m.LastReceivedAt
		}
	}
	s.LastIngestAt = lastIngest
	return s
}
