package report

import (
	"bytes"
	"fmt"

	"github.com/jung-kurt/gofpdf"
)

// Host — минимальное представление хоста для отчётов.
type Host struct {
	HostID uint64 `json:"hostid"`
	Name   string `json:"name"`
	Status int    `json:"status"`
}

// Generate формирует PDF со списком переданных хостов.
func Generate(title string, hosts []Host) ([]byte, error) {
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.AddPage()

	pdf.SetFont("Arial", "B", 16)
	pdf.Cell(0, 10, title)
	pdf.Ln(12)

	pdf.SetFont("Arial", "", 10)
	for _, h := range hosts {
		pdf.Cell(0, 6, fmt.Sprintf("%-5d  %-40s  %s", h.HostID, h.Name, statusText(h.Status)))
		pdf.Ln(6)
	}

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func statusText(status int) string {
	if status == 0 {
		return "Monitored"
	}
	return "Unmonitored"
}
