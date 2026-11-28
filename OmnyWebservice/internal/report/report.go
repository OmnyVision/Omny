package report

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/jung-kurt/gofpdf"
	"golang.org/x/image/font/sfnt"
)

//go:embed fonts/DejaVuSansCondensed.ttf
var regular []byte

//go:embed fonts/DejaVuSansCondensed-Bold.ttf
var bold []byte

var parseFont = sync.OnceValues(func() (*sfnt.Font, error) { return sfnt.Parse(regular) })
var ErrPageLimit = errors.New("PDF page limit exceeded")

type Host struct {
	HostID uint64 `json:"hostid"`
	Name   string `json:"name"`
	Status int    `json:"status"`
}

func Generate(ctx context.Context, title string, hosts []Host, maxPages int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	font, err := parseFont()
	if err != nil {
		return nil, err
	}
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.SetAutoPageBreak(false, 0)
	pdf.AddUTF8FontFromBytes("DejaVu", "", regular)
	pdf.AddUTF8FontFromBytes("DejaVu", "B", bold)
	if err := pdf.Error(); err != nil {
		return nil, err
	}
	width, height := pdf.GetPageSize()
	const margin, idWidth, statusWidth, lineHeight, bodyTop = 12., 42., 34., 5., 30.
	nameWidth := width - 2*margin - idWidth - statusWidth
	bottom := height - margin
	y := bodyTop
	cell := func(x, y, w, h float64, text string) {
		pdf.SetXY(x, y)
		pdf.CellFormat(w, h, text, "", 0, "L", false, 0, "")
	}
	newPage := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if pdf.PageNo() >= maxPages {
			return ErrPageLimit
		}
		pdf.AddPage()
		pdf.SetFont("DejaVu", "B", 14)
		cell(margin, 10, width-60, 8, title)
		pdf.SetFont("DejaVu", "", 9)
		cell(width-margin-statusWidth, 10, statusWidth, 8, fmt.Sprintf("Стр. %d", pdf.PageNo()))
		pdf.SetFont("DejaVu", "B", 10)
		cell(margin, 21, idWidth, 7, "ID")
		cell(margin+idWidth, 21, nameWidth, 7, "Имя")
		cell(margin+idWidth+nameWidth, 21, statusWidth, 7, "Статус")
		pdf.SetFont("DejaVu", "", 10)
		y = bodyTop
		return pdf.Error()
	}
	if err := newPage(); err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		cell(margin, y, nameWidth, lineHeight, "Нет хостов")
	}
	var glyphs sfnt.Buffer
	replacement := map[rune]rune{}
	for _, host := range hosts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name, err := printableName(ctx, host.Name, font, &glyphs, replacement)
		if err != nil {
			return nil, err
		}
		lines := pdf.SplitText(name, nameWidth)
		if len(lines) == 0 {
			lines = []string{""}
		}
		slots := func() int { return int((bottom - y) / lineHeight) }
		if len(lines) > slots() && len(lines) <= int((bottom-bodyTop)/lineHeight) {
			if err := newPage(); err != nil {
				return nil, err
			}
		}
		for len(lines) > 0 {
			if slots() == 0 {
				if err := newPage(); err != nil {
					return nil, err
				}
			}
			n := min(slots(), len(lines))
			cell(margin, y, idWidth, lineHeight, strconv.FormatUint(host.HostID, 10))
			cell(margin+idWidth+nameWidth, y, statusWidth, lineHeight, statusText(host.Status))
			for _, line := range lines[:n] {
				cell(margin+idWidth, y, nameWidth, lineHeight, line)
				y += lineHeight
			}
			lines = lines[n:]
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// printableName restricts names to glyphs supported by both the font and the PDF encoder.
func printableName(ctx context.Context, original string, font *sfnt.Font, glyphs *sfnt.Buffer, replacement map[rune]rune) (string, error) {
	var name strings.Builder
	for _, r := range original {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		v, ok := replacement[r]
		if !ok {
			v = r
			switch {
			case unicode.IsSpace(r):
				v = ' '
			case r > 0xffff || unicode.IsControl(r):
				v = '?'
			default:
				idx, err := font.GlyphIndex(glyphs, r)
				if err != nil {
					return "", err
				}
				if idx == 0 {
					v = '?'
				}
			}
			if r <= 0xffff {
				replacement[r] = v
			}
		}
		name.WriteRune(v)
	}
	return name.String(), nil
}

func statusText(status int) string {
	if status == 0 {
		return "Monitored"
	}
	return "Unmonitored"
}
