package history

import (
	"strings"
	"testing"

	"omny.dev/server/internal/store"
)

func TestMetricOwnershipFence(t *testing.T) {
	id := "ol1:" + strings.Repeat("0", 32) + ":" + strings.Repeat("1", 32) + ":" + strings.Repeat("2", 64)
	got, err := prepare("batch", []store.Sample{{ID: id}, {ID: "ol1:legacy"}})
	if err != nil || len(got) != 2 || got[0].Reason != "sample_id_conflict" || got[1].Reason != "" {
		t.Fatal(got, err)
	}
}
