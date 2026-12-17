package protocol

import (
	"regexp"
	"time"
)

// LogPermitTTL and LogPermitSkew mirror the snapshot wire contract.
// OmnyLogs tests enforce parity without adding gRPC to Agent.
const (
	LogPermitTTL  = 60 * time.Second
	LogPermitSkew = 2 * time.Second
)

// LogNamespace identifies a syntactically valid ol1 ID. Only a verified
// installation policy can authorize it. Legacy IDs have an empty namespace.
type LogNamespace struct{ Installation, Generation string }

var ol1 = regexp.MustCompile(`^ol1:[0-9a-f]{32}:[0-9a-f]{32}:[0-9a-f]{64}$`)

func ParseLogID(id string) (LogNamespace, bool) {
	if len(id) == 134 && ol1.MatchString(id) {
		return LogNamespace{id[4:36], id[37:69]}, true
	}
	return LogNamespace{}, ValidSampleID(id)
}

// LogPermit is returned only over the verified direct log transport.
type LogPermit struct {
	Namespace LogNamespace `json:"namespace"`
	Until     int64        `json:"until_ms"`
}
