package protocol

import (
	"encoding/json"
	"testing"
)

func TestPSKRoundTrip(t *testing.T) {
	psk := PSK{Identity: "omny-01", Secret: "s3cret"}
	b, err := json.Marshal(psk)
	if err != nil {
		t.Fatal(err)
	}
	var got PSK
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Identity != "omny-01" || got.Secret != "s3cret" {
		t.Fatalf("bad round trip: %+v", got)
	}
}

func TestTLSModesAreDistinct(t *testing.T) {
	groups := [][]int{
		{TLSConnectUnencrypted, TLSConnectPSK, TLSConnectCert},
		{TLSAcceptUnencrypted, TLSAcceptPSK, TLSAcceptCert},
	}
	for _, group := range groups {
		seen := map[int]bool{}
		for _, m := range group {
			if seen[m] {
				t.Fatalf("duplicate TLS mode flag: %d", m)
			}
			seen[m] = true
		}
	}
}
