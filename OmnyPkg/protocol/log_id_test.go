package protocol

import (
	"strings"
	"testing"
)

func TestLogIDFormat(t *testing.T) {
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	id := "ol1:" + a + ":" + b + ":" + a + b
	for _, s := range []string{"", id[:129], id[:133], id + "0", id + " ", strings.ToUpper(id), strings.Replace(id, ":", "-", 1), "A\x00", " id", "id ", strings.Repeat("я", 65), string([]byte{255})} {
		if _, ok := ParseLogID(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{id[:127], id[:128], strings.Repeat("я", 64), "ol1:old"} {
		if k, ok := ParseLogID(s); !ok || k != (LogNamespace{}) || !ValidSampleID(s) {
			t.Error(s)
		}
	}
	if k, ok := ParseLogID(id); !ok || k != (LogNamespace{a, b}) || ValidSampleID(id) {
		t.Fatal(k)
	}
}
