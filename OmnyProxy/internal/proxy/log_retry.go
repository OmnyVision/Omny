package proxy

import (
	"time"

	"omny.dev/proxy/internal/spool"
)

type logAssignment struct {
	host   string
	id     uint64
	config string
}

func assignmentOf(part *spool.Batch) logAssignment {
	entry := part.Entries[0]
	return logAssignment{entry.Host, entry.HostID, entry.ConfigID}
}

// One endpoint is active at a time. Changing it discards the previous endpoint's timers.
type logRetryPolicy struct {
	address         string
	endpointReadyAt time.Time
	assignments     map[logAssignment]time.Time
	nextPrune       time.Time
}

const maxLogRetryAssignments = 4096

func (p *logRetryPolicy) useAddress(address string, now time.Time) {
	if address != p.address {
		*p = logRetryPolicy{address: address}
	}
	if !now.Before(p.nextPrune) {
		for key, until := range p.assignments {
			if !now.Before(until) {
				delete(p.assignments, key)
			}
		}
		p.nextPrune = now.Add(logRetryInterval)
	}
}

func (p *logRetryPolicy) ready(key logAssignment, now time.Time) bool {
	return !now.Before(p.endpointReadyAt) && !now.Before(p.assignments[key])
}

func (p *logRetryPolicy) transportFailed(now time.Time) {
	p.endpointReadyAt = now.Add(logRetryInterval)
}

func (p *logRetryPolicy) acknowledged(key logAssignment, now time.Time, pending bool) {
	if !pending {
		delete(p.assignments, key)
		return
	}
	if p.assignments == nil {
		p.assignments = make(map[logAssignment]time.Time)
	}
	if len(p.assignments) == maxLogRetryAssignments {
		// Prefer expiring the oldest entry to blocking new assignments.
		var first logAssignment
		var earliest time.Time
		for key, until := range p.assignments {
			if earliest.IsZero() || until.Before(earliest) {
				first, earliest = key, until
			}
		}
		delete(p.assignments, first)
	}
	p.assignments[key] = now.Add(logRetryInterval)
}
