package protocol

import (
	"encoding/hex"
	"testing"
)

func TestVMLogReceiptFingerprint(t *testing.T) {
	// Wire-compatible pre-split receipt, calculated before clock=0 is defaulted.
	e := LogEntry{SampleID: "ignore-id", Host: "overridden", Source: "syslog", Message: "строка", Severity: "INFO"}
	got := ReceiptHash(LogFingerprint("host", e), -1)
	if hex.EncodeToString(got) != "090b497c22c1b5c24dcaa8320479497f4d00e894b9482b31d817d055299c6fa3" {
		t.Fatalf("incompatible fingerprint: %x", got)
	}
}
