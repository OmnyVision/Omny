package protocol

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

func VerifiedFingerprint(state tls.ConnectionState) string {
	if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return ""
	}
	sum := sha256.Sum256(state.VerifiedChains[0][0].Raw)
	return hex.EncodeToString(sum[:])
}
func ValidSampleID(id string) bool {
	return len(id) > 0 && len(id) <= 128 && strings.TrimSpace(id) == id && utf8.ValidString(id) && !strings.ContainsRune(id, 0)
}
