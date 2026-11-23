// Package invpdf writes the PDF of a quote or an invoice with the standard
// library only (CLAUDE.md allows no PDF library). It writes PDF 1.4 text and
// rules in the built-in Helvetica fonts, not embedded, in WinAnsiEncoding:
// a character outside it prints as "?". There is no cipher or hash here.
//
// The output is deterministic: the same Doc gives the same bytes, so a
// golden file can pin it. It carries only what the Doc holds; nothing of
// New Mill is added.
package invpdf

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Paper sizes in points.
type Paper struct{ W, H float64 }

var (
	Letter = Paper{612, 792}
	A4     = Paper{595, 842}
)

// Row is one line of the table.
type Row struct {
	Description string
	Quantity    string // already formatted, e.g. "1.5"
	UnitPrice   string // e.g. "$160.00"
	Amount      string
}

// Doc is everything printed.
type Doc struct {
	Paper           Paper
	Heading         string      // "Invoice", "Quote"
	BusinessName    string      // may be empty
	BusinessAddress []string    // may be empty
	Meta            [][2]string // label, value: "Number", "INV-000001"
	BillTo          []string    // may be empty
	Title           string      // may be empty
	Rows            []Row
	Total           string
	Notes           string
}

// ErrTooLong is returned for a Doc that would take more than MaxPages.
var ErrTooLong = errors.New("invpdf: document too long")

// MaxPages bounds the output.
const MaxPages = 50

const (
	margin   = 50.0
	fontBody = 10.0
	leading  = 13.0
	footerY  = 30.0
)

// Column x positions as fractions of the text width: description, quantity
// (right edge), unit price (right edge), amount (right edge).
const (
	colQtyRight   = 0.66
	colPriceRight = 0.83
)

// The Helvetica widths (per 1000 units) this package relies on to place
// right-aligned figures. Any other character is measured at 611, wider
// than most, so measured text never overruns.
var widths = map[rune]int{
	' ': 278, '$': 556, ',': 278, '.': 278, '-': 333, '(': 333, ')': 333, '/': 278, ':': 278,
	'0': 556, '1': 556, '2': 556, '3': 556, '4': 556, '5': 556, '6': 556, '7': 556, '8': 556, '9': 556,
}

func textWidth(s string, size float64) float64 {
	w := 0
	for _, r := range s {
		if v, ok := widths[r]; ok {
			w += v
		} else {
			w += 611
		}
	}
	return float64(w) * size / 1000
}

// winAnsi maps r to its WinAnsiEncoding byte, or '?' when it has none.
func winAnsi(r rune) byte {
	switch {
	case r >= 0x20 && r <= 0x7e:
		return byte(r)
	case r >= 0xa0 && r <= 0xff:
		return byte(r)
	}
	switch r {
	case '€':
		return 0x80
	case '‘':
		return 0x91
	case '’':
		return 0x92
	case '“':
		return 0x93
	case '”':
		return 0x94
	case '•':
		return 0x95
	case '–':
		return 0x96
	case '—':
		return 0x97
	}
	return '?'
}

// literal is s as a PDF literal string, escaped.
func literal(s string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range s {
		c := winAnsi(r)
		switch c {
		case '(', ')', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte(')')
	return b.String()
}

// wrap splits s into lines no wider than w at size, breaking at spaces, and
// breaking a word that alone is too wide.
func wrap(s string, w, size float64) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := ""
		for _, word := range words {
			for textWidth(word, size) > w {
				n := 1
				for n < utf8.RuneCountInString(word) && textWidth(string([]rune(word)[:n+1]), size) <= w {
					n++
				}
				if line != "" {
					out = append(out, line)
					line = ""
				}
				out = append(out, string([]rune(word)[:n]))
				word = string([]rune(word)[n:])
			}
			try := word
			if line != "" {
				try = line + " " + word
			}
			if textWidth(try, size) <= w {
				line = try
				continue
			}
			out = append(out, line)
			line = word
		}
		out = append(out, line)
	}
	return out
}

type page struct{ b bytes.Buffer }

func (p *page) text(font string, size, x, y float64, s string) {
	fmt.Fprintf(&p.b, "BT /%s %s Tf %s %s Td %s Tj ET\n", font, num(size), num(x), num(y), literal(s))
}

func (p *page) right(font string, size, xRight, y float64, s string) {
	p.text(font, size, xRight-textWidth(s, size), y, s)
}

func (p *page) rule(x1, y1, x2, y2 float64) {
	fmt.Fprintf(&p.b, "0.5 w %s %s m %s %s l S\n", num(x1), num(y1), num(x2), num(y2))
}

// num prints a coordinate with two decimals at most, no trailing zeros.
func num(f float64) string {
	s := fmt.Sprintf("%.2f", f)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

type layout struct {
	d     Doc
	pages []*page
	cur   *page
	y     float64
	left  float64
	right float64
}

func (l *layout) newPage() error {
	if len(l.pages) == MaxPages {
		return ErrTooLong
	}
	l.cur = &page{}
	l.pages = append(l.pages, l.cur)
	l.y = l.d.Paper.H - margin
	return nil
}

// need starts a new page (with the table header again when inTable) if
// fewer than h points are left above the footer.
func (l *layout) need(h float64, inTable bool) error {
	if l.y-h >= margin+footerY {
		return nil
	}
	if err := l.newPage(); err != nil {
		return err
	}
	if inTable {
		l.tableHeader()
	}
	return nil
}

func (l *layout) x(frac float64) float64 { return l.left + (l.right-l.left)*frac }

func (l *layout) tableHeader() {
	l.cur.text("F2", fontBody, l.left, l.y, "Description")
	l.cur.right("F2", fontBody, l.x(colQtyRight), l.y, "Qty")
	l.cur.right("F2", fontBody, l.x(colPriceRight), l.y, "Unit price")
	l.cur.right("F2", fontBody, l.right, l.y, "Amount")
	l.y -= 5
	l.cur.rule(l.left, l.y, l.right, l.y)
	l.y -= leading
}

// Render writes d as a PDF.
func Render(d Doc) ([]byte, error) {
	if d.Paper.W == 0 {
		d.Paper = Letter
	}
	l := &layout{d: d, left: margin, right: d.Paper.W - margin}
	if err := l.newPage(); err != nil {
		return nil, err
	}
	top := l.y
	// Business, top left.
	y := top
	if d.BusinessName != "" {
		l.cur.text("F2", 14, l.left, y, d.BusinessName)
		y -= 18
	}
	for _, a := range d.BusinessAddress {
		l.cur.text("F1", fontBody, l.left, y, a)
		y -= leading
	}
	// Heading and meta, top right.
	ry := top
	l.cur.right("F2", 20, l.right, ry, d.Heading)
	ry -= 24
	for _, m := range d.Meta {
		l.cur.right("F1", fontBody, l.right, ry, m[0]+": "+m[1])
		ry -= leading
	}
	l.y = min(y, ry) - leading
	if len(d.BillTo) > 0 {
		l.cur.text("F2", fontBody, l.left, l.y, "Bill to")
		l.y -= leading
		for _, b := range d.BillTo {
			l.cur.text("F1", fontBody, l.left, l.y, b)
			l.y -= leading
		}
		l.y -= leading / 2
	}
	if d.Title != "" {
		for _, t := range wrap(d.Title, l.right-l.left, 12) {
			if err := l.need(16, false); err != nil {
				return nil, err
			}
			l.cur.text("F2", 12, l.left, l.y, t)
			l.y -= 16
		}
		l.y -= leading / 2
	}
	if err := l.need(3*leading, false); err != nil {
		return nil, err
	}
	l.tableHeader()
	descW := l.x(colQtyRight) - l.left - textWidth("0000000.000", fontBody) - 6
	for _, r := range d.Rows {
		lines := wrap(r.Description, descW, fontBody)
		if err := l.need(float64(len(lines))*leading, true); err != nil {
			return nil, err
		}
		l.cur.right("F1", fontBody, l.x(colQtyRight), l.y, r.Quantity)
		l.cur.right("F1", fontBody, l.x(colPriceRight), l.y, r.UnitPrice)
		l.cur.right("F1", fontBody, l.right, l.y, r.Amount)
		for _, line := range lines {
			l.cur.text("F1", fontBody, l.left, l.y, line)
			l.y -= leading
		}
	}
	if err := l.need(2*leading, true); err != nil {
		return nil, err
	}
	l.y += leading - 5
	l.cur.rule(l.left, l.y, l.right, l.y)
	l.y -= leading
	l.cur.right("F2", fontBody, l.x(colPriceRight), l.y, "Total")
	l.cur.right("F2", fontBody, l.right, l.y, d.Total)
	l.y -= 2 * leading
	if strings.TrimSpace(d.Notes) != "" {
		if err := l.need(2*leading, false); err != nil {
			return nil, err
		}
		l.cur.text("F2", fontBody, l.left, l.y, "Notes")
		l.y -= leading
		for _, line := range wrap(d.Notes, l.right-l.left, fontBody) {
			if err := l.need(leading, false); err != nil {
				return nil, err
			}
			l.cur.text("F1", fontBody, l.left, l.y, line)
			l.y -= leading
		}
	}
	for i, p := range l.pages {
		p.right("F1", 8, l.right, footerY, fmt.Sprintf("Page %d of %d", i+1, len(l.pages)))
	}
	return write(d.Paper, l.pages), nil
}

// write assembles the objects: 1 catalog, 2 pages, 3 and 4 the fonts, then
// a page and its content stream for each page.
func write(p Paper, pages []*page) []byte {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 %s %s] >>",
		strings.Join(kids, " "), len(pages), num(p.W), num(p.H)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for i, pg := range pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", 6+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", pg.b.Len(), pg.b.String()))
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes()
}
