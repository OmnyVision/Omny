package history

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"omny.dev/server/internal/store"
	"slices"
)

// Выбор разрешённых хостов по удостоверению, проверенному TLS при рукопожатии.
func AllowedHosts(sources map[string][]string, state *tls.ConnectionState) ([]string, bool) {
	if sources == nil {
		return nil, true
	}
	if state == nil || len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return nil, false
	}
	sum := sha256.Sum256(state.VerifiedChains[0][0].Raw)
	hosts := sources[hex.EncodeToString(sum[:])]
	if len(hosts) == 0 {
		return nil, false
	}
	return hosts, true
}

// Проверка адреса отправителя перед поиском квитанции.
func Authorize(s *store.Sample, hosts []string) {
	s.AllowedHosts = hosts
	if hosts != nil && s.Address.Host != "" && !slices.Contains(hosts, s.Address.Host) {
		s.Reason = "source_mismatch"
	}
}
