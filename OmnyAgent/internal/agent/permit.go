package agent

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"omny.dev/pkg/protocol"
)

func prefix(ns protocol.LogNamespace) string {
	return "ol1:" + ns.Installation + ":" + ns.Generation + ":"
}
func permitValid(p protocol.LogPermit, now time.Time) bool {
	until := time.UnixMilli(p.Until)
	if !now.Add(2*time.Second).Before(until) || until.After(now.Add(62*time.Second)) {
		return false
	}
	ns, ok := protocol.ParseLogID(prefix(p.Namespace) + strings.Repeat("0", 64))
	return ok && ns.Installation != "" && ns == p.Namespace
}

func (s *Scheduler) refreshPermit() {
	if s.DeliveryStatus().LogRoute != routeDirect {
		return
	}
	var p protocol.LogPermit
	if err := s.exchangeLogs(map[string]string{"request": "log namespace", "host": s.hostname}, &p); err != nil || !permitValid(p, time.Now()) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.LogRoute == routeDirect {
		s.permit = p
	}
}

func (s *Scheduler) logID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.LogRoute != routeDirect || !permitValid(s.permit, time.Now()) {
		return sampleID()
	}
	var id [32]byte
	rand.Read(id[:])
	return prefix(s.permit.Namespace) + hex.EncodeToString(id[:])
}
