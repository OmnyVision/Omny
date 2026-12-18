package ingest

import (
	"sync"
	"time"

	"omny.dev/proto/access"
)

type absenceKey struct {
	payload [32]byte
	id      string
}
type absence struct {
	generation int64
	seen       time.Time
}
type absentHosts struct {
	mu      sync.Mutex
	pending map[absenceKey]absence
}

// A lease lasts at most TTL. After TTL plus clock allowance, a valid newer
// lease necessarily represents a cut after the first attempt for this ID.
// Eviction, restart or a different replica can only postpone a refusal.
func (a *absentHosts) confirmed(payload [32]byte, id string, generation int64, now time.Time) bool {
	if id == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := absenceKey{payload, id}
	if first, ok := a.pending[k]; ok {
		return generation > first.generation && now.Sub(first.seen) > access.TTL+2*access.Skew
	}
	if a.pending == nil {
		a.pending = make(map[absenceKey]absence)
	}
	if len(a.pending) >= 10000 {
		for key := range a.pending {
			delete(a.pending, key)
			break
		}
	}
	a.pending[k] = absence{generation, now}
	return false
}
