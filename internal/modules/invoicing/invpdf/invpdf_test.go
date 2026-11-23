package invpdf

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden file")

func synthDoc() Doc {
	return Doc{
		Paper: Letter, Heading: "Invoice",
		BusinessName:    "SYNTH Business (Test)",
		BusinessAddress: []string{"1 SYNTH Street", "Testville, ZZ 00000"},
		Meta:            [][2]string{{"Number", "INV-000001"}, {"Issued", "2026-11-23"}, {"Due", "2026-12-23"}},
		BillTo:          []string{"SYNTH Customer"},
		Title:           "SYNTH work for November",
		Rows: []Row{
			{Description: "SYNTH consult", Quantity: "1", UnitPrice: "$160.00", Amount: "$160.00"},
			{Description: "SYNTH follow-up with a long description that has to wrap onto a second line in the table", Quantity: "0.5", UnitPrice: "$80.01", Amount: "$40.01"},
			{Description: "Back\\slash (and parens) café – €", Quantity: "2", UnitPrice: "$0.00", Amount: "$0.00"},
		},
		Total: "$200.01",
		Notes: "SYNTH note.\nPay within 30 days.",
	}
}

// checkXref reads the PDF back: header, trailer, and every xref offset
// pointing at its "n 0 obj".
func checkXref(t *testing.T, b []byte) int {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("header or trailer missing")
	}
	m := regexp.MustCompile(`startxref\n(\d+)\n`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no startxref")
	}
	at, _ := strconv.Atoi(string(m[1]))
	if !bytes.HasPrefix(b[at:], []byte("xref\n")) {
		t.Fatal("startxref does not point at xref")
	}
	lines := strings.Split(string(b[at:]), "\n")
	var n int
	fmt.Sscanf(lines[1], "0 %d", &n)
	for i := 1; i < n; i++ {
		off, _ := strconv.Atoi(lines[2+i][:10])
		want := fmt.Sprintf("%d 0 obj\n", i)
		if !bytes.HasPrefix(b[off:], []byte(want)) {
			t.Fatalf("xref entry %d does not point at its object", i)
		}
	}
	for _, s := range regexp.MustCompile(`/Length (\d+) >>\nstream\n`).FindAllSubmatchIndex(b, -1) {
		l, _ := strconv.Atoi(string(b[s[2]:s[3]]))
		if !bytes.HasPrefix(b[s[1]+l:], []byte("endstream")) {
			t.Fatal("stream length wrong")
		}
	}
	return bytes.Count(b, []byte("/Type /Page "))
}

func TestRenderGolden(t *testing.T) {
	b, err := Render(synthDoc())
	if err != nil {
		t.Fatal(err)
	}
	if pages := checkXref(t, b); pages != 1 {
		t.Fatalf("pages = %d", pages)
	}
	again, _ := Render(synthDoc())
	if !bytes.Equal(b, again) {
		t.Fatal("output is not deterministic")
	}
	golden := "testdata/invoice.golden.pdf"
	if *update {
		if err := os.WriteFile(golden, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, want) {
		t.Fatal("output differs from the golden file; run with -update after checking it")
	}
	for _, s := range []string{`(Back\\slash \(and parens\) caf` + "\xe9 \x96 \x80)", "(Page 1 of 1)", "(Total)", "(SYNTH Business \\(Test\\))"} {
		if !bytes.Contains(b, []byte(s)) {
			t.Errorf("missing %q", s)
		}
	}
	if bytes.Contains(b, []byte("New Mill")) {
		t.Fatal("the PDF carries New Mill")
	}
}

func TestRenderPagesAndLimits(t *testing.T) {
	d := synthDoc()
	d.Paper = A4
	d.Rows = nil
	for i := 0; i < 100; i++ {
		d.Rows = append(d.Rows, Row{Description: fmt.Sprintf("SYNTH line %d", i), Quantity: "1", UnitPrice: "$1.00", Amount: "$1.00"})
	}
	b, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	pages := checkXref(t, b)
	if pages < 2 {
		t.Fatalf("100 lines on %d page(s)", pages)
	}
	if !bytes.Contains(b, []byte(fmt.Sprintf("(Page %d of %d)", pages, pages))) || !bytes.Contains(b, []byte("/MediaBox [0 0 595 842]")) {
		t.Fatal("footer or paper")
	}
	// The table header repeats on each page.
	if got := bytes.Count(b, []byte("(Unit price)")); got != pages {
		t.Fatalf("table header on %d of %d pages", got, pages)
	}
	d.Notes = strings.Repeat("SYNTH ", 60000)
	if _, err := Render(d); err != ErrTooLong {
		t.Fatalf("err = %v, want ErrTooLong", err)
	}
}

func TestWrap(t *testing.T) {
	for _, l := range wrap(strings.Repeat("W", 300)+" short", 100, 10) {
		if textWidth(l, 10) > 100 {
			t.Fatalf("line too wide: %q", l)
		}
	}
	if got := wrap("a\n\nb", 100, 10); len(got) != 3 || got[1] != "" {
		t.Fatalf("paragraphs: %q", got)
	}
}
