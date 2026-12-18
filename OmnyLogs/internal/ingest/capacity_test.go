package ingest

import (
	"omny.dev/proto/access"
	"testing"
)

func TestSnapshotCapacityWarning(t *testing.T) {
	const rows = access.MaxRows * 8 / 10
	const size = access.MaxBytes * 8 / 10
	const source = access.MaxSourceBytes * 8 / 10
	if nearSnapshotCapacity(rows-1, size-1, source-1) {
		t.Fatal("early warning")
	}
	if !nearSnapshotCapacity(rows, 0, 0) || !nearSnapshotCapacity(0, size, 0) || !nearSnapshotCapacity(0, 0, source) {
		t.Fatal("missing capacity warning")
	}
}
