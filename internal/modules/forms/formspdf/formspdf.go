// Package formspdf writes the signed copy of a form response as a PDF, with
// the Go standard library only: the two standard Type 1 fonts Helvetica and
// Helvetica-Bold (not embedded), text in WinAnsi encoding, and a drawn
// signature as vector lines. The output is deterministic: the same response
// gives the same bytes, with no creation date in it.
//
// The copy carries nothing of New Mill: it is the clinic's document. It makes
// no claim about the legal effect of the signature.
//
// Text wrapping uses an average character width, not the fonts' metrics, so
// a line of wide letters may run a little past its measure; the margins
// leave room for that.
package formspdf

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
)

// Page geometry, in points: US Letter with 54 pt margins.
const (
	pageW   = 612.0
	pageH   = 792.0
	margin  = 54.0
	bottom  = 72.0 // the footer lives below this line
	textW   = pageW - 2*margin
	avgEm   = 0.56 // average Helvetica glyph width, in em
	boxW    = 240.0
	boxH    = 80.0
	maxPage = 500
)

// ErrTooLong is returned when the document would pass maxPage pages.
var ErrTooLong = errors.New("formspdf: document too long")

// Render is a formsvc.Renderer.
func Render(d formsvc.SignedDoc) ([]byte, error) {
	w := &writer{}
	w.newPage()
	r, v, sig := d.Response, d.Version, d.Signature

	w.text(v.TemplateName, true, 16)
	w.gap(4)
	w.text(fmt.Sprintf("Version %d. Response %s.", v.Version, r.ID), false, 9)
	w.gap(12)

	for _, f := range v.Definition.Fields {
		if f.Kind == forms.KindInfo {
			w.para(f.Text, false, 10)
			w.gap(8)
			continue
		}
		w.para(f.Label, true, 10)
		ans := d.Answers[f.Key]
		if ans == "" {
			ans = "(no answer)"
		}
		w.para(ans, false, 10)
		w.gap(8)
	}

	w.gap(8)
	w.need(boxH + 120)
	w.text("Signature", true, 12)
	w.gap(4)
	if v.Definition.Statement != "" {
		w.para(v.Definition.Statement, false, 10)
		w.gap(4)
	}
	w.para("Consent agreed to: "+sig.ConsentText, false, 10)
	w.gap(6)
	switch d.Mark.Kind {
	case forms.MarkTyped:
		w.para("Typed signature: "+d.Mark.TypedName, true, 12)
	case forms.MarkDrawn:
		w.text("Drawn signature:", false, 10)
		w.gap(4)
		w.drawn(d.Mark.Strokes)
	default:
		return nil, errors.New("formspdf: unknown mark")
	}
	w.gap(6)
	signer := "the signed-in staff member"
	if sig.SignerKind == forms.SignerInPerson {
		signer = "a person in the presence of the signed-in staff member"
	}
	w.para("Signed by "+signer+" (staff user "+sig.SignerUserID+"), identity check: "+sig.IdentityCheck+".", false, 9)
	w.para("Signed at "+sig.SignedAt.UTC().Format(time.RFC3339)+" (UTC, set by the server).", false, 9)
	w.para("Document SHA-256: "+sig.DocumentSHA256, false, 9)

	if len(w.pages) > maxPage {
		return nil, ErrTooLong
	}
	footer := fmt.Sprintf("Response %s. Signed %s UTC. Document SHA-256 %s.", r.ID,
		sig.SignedAt.UTC().Format("2006-01-02 15:04:05"), sig.DocumentSHA256)
	return w.finish(footer), nil
}

type writer struct {
	pages []*bytes.Buffer
	cur   *bytes.Buffer
	y     float64
}

func (w *writer) newPage() {
	w.cur = &bytes.Buffer{}
	w.pages = append(w.pages, w.cur)
	w.y = pageH - margin
}

// need starts a new page unless h points fit above the bottom.
func (w *writer) need(h float64) {
	if w.y-h < bottom {
		w.newPage()
	}
}

func (w *writer) gap(h float64) { w.y -= h }

// text writes one line, cut to fit, at the left margin.
func (w *writer) text(s string, bold bool, size float64) {
	lines := wrap(s, size)
	if len(lines) == 0 {
		lines = []string{""}
	}
	w.line(lines[0], bold, size)
}

// para writes s wrapped to the text width, keeping its line breaks.
func (w *writer) para(s string, bold bool, size float64) {
	for _, l := range wrap(s, size) {
		w.line(l, bold, size)
	}
}

func (w *writer) line(s string, bold bool, size float64) {
	lead := size * 1.3
	w.need(lead)
	w.y -= lead
	font := "F1"
	if bold {
		font = "F2"
	}
	fmt.Fprintf(w.cur, "BT /%s %s Tf %s %s Td (%s) Tj ET\n", font, num(size), num(margin), num(w.y), escape(s))
}

// drawn draws strokes inside a boxW by boxH frame. The signing pad is three
// wide by one high, and each axis of a point is scaled to 0..StrokeBox on
// its own (see forms.Point), so the frame has the pad's proportions.
func (w *writer) drawn(strokes [][]forms.Point) {
	w.need(boxH + 4)
	top := w.y
	x0, y0 := margin, top-boxH
	fmt.Fprintf(w.cur, "0.6 G 0.5 w %s %s %s %s re S\n", num(x0), num(y0), num(boxW), num(boxH))
	sx, sy := boxW/forms.StrokeBox, boxH/forms.StrokeBox
	fmt.Fprintf(w.cur, "0 G 1.2 w 1 J 1 j\n")
	for _, st := range strokes {
		if len(st) == 0 {
			continue
		}
		px := func(p forms.Point) (float64, float64) {
			return x0 + float64(p[0])*sx, top - float64(p[1])*sy
		}
		x, y := px(st[0])
		fmt.Fprintf(w.cur, "%s %s m\n", num(x), num(y))
		if len(st) == 1 {
			fmt.Fprintf(w.cur, "%s %s l\n", num(x+0.5), num(y))
		}
		for _, p := range st[1:] {
			x, y = px(p)
			fmt.Fprintf(w.cur, "%s %s l\n", num(x), num(y))
		}
		fmt.Fprintf(w.cur, "S\n")
	}
	w.y = y0 - 4
}

// finish lays out the objects: catalog, pages, two fonts, then a page and
// its content for each page, and the cross-reference table.
func (w *writer) finish(footer string) []byte {
	n := len(w.pages)
	var out bytes.Buffer
	offsets := make([]int, 0, 4+2*n)
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	kids := make([]string, n)
	for i := range kids {
		kids[i] = strconv.Itoa(5+2*i) + " 0 R"
	}
	obj("<< /Type /Pages /Kids [" + strings.Join(kids, " ") + "] /Count " + strconv.Itoa(n) + " >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for i, p := range w.pages {
		var c bytes.Buffer
		c.Write(p.Bytes())
		fl := wrap(footer, 7)
		y := 40.0
		for _, l := range fl {
			fmt.Fprintf(&c, "BT /F1 7 Tf %s %s Td (%s) Tj ET\n", num(margin), num(y), escape(l))
			y -= 9
		}
		fmt.Fprintf(&c, "BT /F1 7 Tf %s %s Td (%s) Tj ET\n", num(pageW-margin-50), num(y),
			escape(fmt.Sprintf("Page %d of %d", i+1, n)))
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", 6+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", c.Len(), c.String()))
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes()
}

// wrap splits s at its line breaks, then each line at spaces to fit the
// text width at size; a word longer than a line is cut.
func wrap(s string, size float64) []string {
	max := int(textW / (size * avgEm))
	if max < 10 {
		max = 10
	}
	var out []string
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	for _, para := range strings.Split(s, "\n") {
		para = strings.ReplaceAll(para, "\t", "    ")
		if para == "" {
			out = append(out, "")
			continue
		}
		line := ""
		for _, word := range strings.Fields(para) {
			for utf8.RuneCountInString(word) > max {
				if line != "" {
					out = append(out, line)
					line = ""
				}
				r := []rune(word)
				out = append(out, string(r[:max]))
				word = string(r[max:])
			}
			switch {
			case line == "":
				line = word
			case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= max:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// escape encodes s in WinAnsi for a PDF string: printable ASCII and Latin-1
// as themselves, the three special characters escaped, anything else "?".
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\' || r == '(' || r == ')':
			b.WriteByte('\\')
			b.WriteByte(byte(r))
		case r >= 0x20 && r <= 0x7e:
			b.WriteByte(byte(r))
		case r >= 0xa0 && r <= 0xff:
			fmt.Fprintf(&b, "\\%03o", r)
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

// num writes a coordinate with at most two decimals.
func num(f float64) string {
	s := strconv.FormatFloat(f, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}
