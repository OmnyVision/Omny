package protocol

import "testing"

func TestLogAddress(t *testing.T) {
	for _, a := range []string{"logs:1", "logs.example:65535", "127.0.0.1:9090", "[::1]:9090", "[fe80::1%en0]:123"} {
		if !ValidLogAddress(a) {
			t.Error(a)
		}
	}
	for _, a := range []string{"", " ", ":9090", "logs", "logs:", " logs:90", "a b:90", "logs:90 ", "logs:-1", "a:0", "a:65536", "a:http", "::1:80", "[logs]:90", "http://host:90"} {
		if ValidLogAddress(a) {
			t.Error(a)
		}
	}
}
