package logtail

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTailerReadsNewLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("old line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	// Существующая строка пропускается.
	lines, err := tr.ReadNew()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 0 {
		t.Fatalf("expected 0 new lines, got %v", lines)
	}

	// Дописываем новые строки.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString("line1\nline2\n")
	f.Close()

	lines, err = tr.ReadNew()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != "line1" || lines[1] != "line2" {
		t.Fatalf("unexpected lines: %v", lines)
	}
}

func TestTailerReopenOnTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	// Дописываем строку, читаем её.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString("before-rotate\n")
	f.Close()
	if _, err := tr.ReadNew(); err != nil {
		t.Fatal(err)
	}

	// Эмулируем copytruncate: обрезаем файл и пишем новую строку.
	if err := os.WriteFile(path, []byte("after-rotate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, err := tr.ReadNew()
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0] != "after-rotate" {
		t.Fatalf("expected after-rotate, got %v", lines)
	}
}

func TestDetectSeverity(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"INFO session opened", "INFO"},
		{"ERROR: disk full", "ERROR"},
		{"failed to connect", "ERROR"},
		{"WARNING low memory", "WARN"},
		{"debug message", "DEBUG"},
		{"CRITICAL temperature", "CRIT"},
	}
	for _, c := range cases {
		if got := DetectSeverity(c.line); got != c.want {
			t.Errorf("DetectSeverity(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

func TestFragmentsAndLineLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reader, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	write := func(s string) {
		t.Helper()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	write("partial")
	if lines, err := reader.ReadNew(); err != nil || len(lines) != 0 {
		t.Fatal(lines, err)
	}
	write(" line\n" + strings.Repeat("a", maxLineSize) + "\n" + strings.Repeat("b", maxLineSize+1) + "\nok\n")
	lines, err := reader.ReadNew()
	if err != nil || len(lines) != 3 || lines[0] != "partial line" || len(lines[1]) != maxLineSize || lines[2] != "ok" || reader.Skipped() != 1 {
		t.Fatalf("lines=%d skipped=%d err=%v", len(lines), reader.Skipped(), err)
	}
}
