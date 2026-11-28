package report

import (
	"bytes"
	"testing"
)

func TestGeneratePDF(t *testing.T) {
	hosts := []Host{
		{HostID: 1, Name: "web-01", Status: 0},
		{HostID: 2, Name: "db-01", Status: 1},
	}
	data, err := Generate("Omny Hosts Report", hosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty PDF")
	}
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		t.Fatalf("not a PDF: %q", data[:8])
	}
}
