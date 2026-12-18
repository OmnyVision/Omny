package agent

import (
	"context"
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
	if !now.Add(protocol.LogPermitSkew).Before(until) || until.After(now.Add(protocol.LogPermitTTL+protocol.LogPermitSkew)) {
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
	if !s.autonomous || s.state.LogRoute != routeDirect || !permitValid(s.permit, time.Now()) {
		return sampleID()
	}
	var id [32]byte
	rand.Read(id[:])
	return prefix(s.permit.Namespace) + hex.EncodeToString(id[:])
}

// Disabling issuance must still let the original receiver drain existing IDs.
func (s *Scheduler) renewForDelivery(ctx context.Context) {
	if !s.autonomous {
		pending, err := s.store.HasExtendedLogs(ctx)
		if err != nil {
			s.log.Error().Err(err).Msg("check queued extended log IDs")
			return
		}
		if !pending {
			return
		}
	}
	s.refreshPermit()
}
