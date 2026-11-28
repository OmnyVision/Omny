package report

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"golang.org/x/image/font/sfnt"
)

func TestGeneratePDF(t *testing.T) {
	hosts := []Host{
		{HostID: 1, Name: "web-01", Status: 0},
		{HostID: 2, Name: "db-01", Status: 1},
	}
	data, err := Generate(context.Background(), "Отчёт по хостам", hosts, 5)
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

func TestPrintableName(t *testing.T) {
	font, err := parseFont()
	if err != nil {
		t.Fatal(err)
	}
	got, err := printableName(context.Background(), "Узел 🌍\tWiii\x00", font, new(sfnt.Buffer), make(map[rune]rune))
	if err != nil || got != "Узел ? Wiii?" {
		t.Fatalf("name %q, err %v", got, err)
	}
}
func TestPageBudget(t *testing.T) {
	data, err := Generate(context.Background(), "Отчёт", []Host{{HostID: 1, Name: strings.Repeat("Ш", 6000)}}, 1)
	if !errors.Is(err, ErrPageLimit) || data != nil {
		t.Fatalf("bytes %d, err %v", len(data), err)
	}
}
