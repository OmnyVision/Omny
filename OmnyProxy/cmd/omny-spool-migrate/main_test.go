package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"omny.dev/proxy/internal/spool"
)

func TestRepeatLegacyImport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool.dat")
	source := []byte("{\"host\":\"vm\",\"values\":[{\"key\":\"a\",\"clock\":1},{\"key\":\"b\",\"clock\":2},{\"key\":\"b\"},{\"key\":\"unassigned\",\"clock\":4}]}\ncorrupt\n")
	if err := os.WriteFile(path, source, 0600); err != nil {
		t.Fatal(err)
	}
	var inventory bytes.Buffer
	if err := run(path, "", false, 1<<20, &inventory); err != nil {
		t.Fatal(err)
	}
	var op operation
	if err := json.NewDecoder(&inventory).Decode(&op); err != nil {
		t.Fatal(err)
	}
	m := manifest{operation: op, Decisions: []decision{{Index: 0, Host: "vm", Key: "a", ItemID: 2, HostID: 1, ConfigID: "v", Disposition: "import"}, {Index: 1, Host: "vm", Key: "b", ItemID: 3, HostID: 1, ConfigID: "v", Disposition: "import"}}}
	b, _ := json.Marshal(m)
	manifestPath := path + ".json"
	if err := os.WriteFile(manifestPath, b, 0600); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		var report bytes.Buffer
		if err := run(path, manifestPath, i > 0, 1<<20, &report); err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSpace(report.Bytes()), []byte("\n"))
		var counts summary
		if err := json.Unmarshal(lines[len(lines)-1], &counts); err != nil {
			t.Fatal(err)
		}
		if counts.Values != 4 || counts.DamagedLines != 1 || counts.MissingTime != 1 || counts.Unresolved != 1 || counts.Eligible != 2 || i == 1 && counts.Imported != 2 || i == 2 && counts.PreviouslyImported != 2 {
			t.Fatal(counts)
		}
	}
	s, err := spool.Open(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Stats().Queue != 2 {
		t.Fatal(s.Stats())
	}
	a, err := s.NextUnseen(nil)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := s.NextUnseen(nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.Entries[0].Value.SampleID == b2.Entries[0].Value.SampleID {
		t.Fatal("colliding IDs")
	}
	archive, err := os.ReadFile(path + ".legacy")
	if err != nil || !bytes.Equal(archive, source) {
		t.Fatal("legacy copy changed", err)
	}
}
