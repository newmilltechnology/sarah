package formspdf

import (
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
)

func sample(mark forms.Mark, longAnswer string) formsvc.SignedDoc {
	at := time.Date(2026, 11, 23, 2, 3, 4, 0, time.UTC)
	d, err := forms.CheckDefinition(forms.Definition{Fields: []forms.Field{
		{Key: "intro", Label: "About", Kind: forms.KindInfo, Text: "SYNTH This is a synthetic consent form (test only).\nSecond line \\ with a backslash."},
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
		{Key: "notes", Label: "Notes", Kind: forms.KindLongText},
		{Key: "agree", Label: "Do you agree?", Kind: forms.KindYesNo},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I have read this form and agree to it."})
	if err != nil {
		panic(err)
	}
	return formsvc.SignedDoc{
		Response: forms.Response{ID: "00000000-0000-4000-8000-000000000001", TenantID: "t"},
		Version:  forms.Version{TemplateName: "SYNTH Consent to services (café)", Version: 3, Definition: d},
		Answers:  forms.Answers{"full_name": "SYNTH Avery Quill", "notes": longAnswer},
		Signature: forms.Signature{SignerKind: forms.SignerInPerson, SignerUserID: "00000000-0000-4000-8000-000000000002",
			IdentityCheck: forms.IdentityStaffSession, ConsentText: forms.DefaultConsentText,
			DocumentSHA256: strings.Repeat("ab", 32), SignedAt: at},
		Mark: mark,
	}
}

var drawn = forms.Mark{Kind: forms.MarkDrawn, Strokes: [][]forms.Point{
	{{20, 600}, {150, 300}, {300, 700}, {450, 250}, {600, 650}, {750, 300}, {950, 500}}, {{500, 800}}}}

// checkStructure checks the cross-reference table points at each object.
func checkStructure(t *testing.T, pdf []byte) int {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(pdf, []byte("%%EOF\n")) {
		t.Fatal("not a PDF")
	}
	m := regexp.MustCompile(`startxref\n(\d+)\n`).FindSubmatch(pdf)
	if m == nil {
		t.Fatal("no startxref")
	}
	at, _ := strconv.Atoi(string(m[1]))
	if !bytes.HasPrefix(pdf[at:], []byte("xref\n")) {
		t.Fatal("startxref does not point at the table")
	}
	rows := regexp.MustCompile(`(\d{10}) 00000 n \n`).FindAllSubmatch(pdf[at:], -1)
	for i, r := range rows {
		off, _ := strconv.Atoi(string(r[1]))
		if !bytes.HasPrefix(pdf[off:], []byte(strconv.Itoa(i+1)+" 0 obj\n")) {
			t.Fatalf("xref row %d is wrong", i+1)
		}
	}
	for _, s := range regexp.MustCompile(`(?s)<< /Length (\d+) >>\nstream\n`).FindAllSubmatchIndex(pdf, -1) {
		n, _ := strconv.Atoi(string(pdf[s[2]:s[3]]))
		if !bytes.HasPrefix(pdf[s[1]+n:], []byte("endstream")) {
			t.Fatal("stream length is wrong")
		}
	}
	return len(rows)
}

func TestRenderTypedAndDrawn(t *testing.T) {
	for _, m := range []forms.Mark{{Kind: forms.MarkTyped, TypedName: "SYNTH Avery Quill"}, drawn} {
		pdf, err := Render(sample(m, "SYNTH short note (with brackets)"))
		if err != nil {
			t.Fatal(err)
		}
		if n := checkStructure(t, pdf); n != 6 {
			t.Fatalf("%s: %d objects, want one page", m.Kind, n)
		}
		again, _ := Render(sample(m, "SYNTH short note (with brackets)"))
		if !bytes.Equal(pdf, again) {
			t.Fatal("not deterministic")
		}
		s := string(pdf)
		for _, want := range []string{"SYNTH Avery Quill", `\(with brackets\)`, `caf\351`, strings.Repeat("ab", 32), "Page 1 of 1"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: missing %q", m.Kind, want)
			}
		}
		for _, banned := range []string{"New Mill", "ESIGN", "UETA", "legally binding"} {
			if strings.Contains(s, banned) {
				t.Errorf("PDF says %q", banned)
			}
		}
		if dir := os.Getenv("FORMS_PDF_OUT"); dir != "" {
			_ = os.WriteFile(dir+"/"+m.Kind+".pdf", pdf, 0o600)
		}
	}
}

func TestRenderPagesAndWrap(t *testing.T) {
	long := strings.Repeat("SYNTH word ", 900) + strings.Repeat("x", 300)
	pdf, err := Render(sample(drawn, long))
	if err != nil {
		t.Fatal(err)
	}
	if n := checkStructure(t, pdf); n < 8 {
		t.Fatalf("long answer gave %d objects, want more than one page", n)
	}
	if dir := os.Getenv("FORMS_PDF_OUT"); dir != "" {
		_ = os.WriteFile(dir+"/long.pdf", pdf, 0o600)
	}
	for _, l := range wrap(long, 10) {
		if len([]rune(l)) > int(textW/(10*avgEm)) {
			t.Fatal("line longer than the measure")
		}
	}
	if got := wrap("a\n\nb", 10); len(got) != 3 || got[1] != "" {
		t.Fatalf("line breaks lost: %q", got)
	}
}

func TestEscape(t *testing.T) {
	if got := escape(`a(b)c\d é 中`); got != `a\(b\)c\\d \351 ?` {
		t.Fatalf("escape = %q", got)
	}
	if num(1) != "1" || num(1.5) != "1.5" || num(0) != "0" || num(12.345) != "12.35" {
		t.Fatal("num")
	}
}

func TestUnknownMark(t *testing.T) {
	if _, err := Render(sample(forms.Mark{Kind: "stamp"}, "")); err == nil {
		t.Fatal("unknown mark rendered")
	}
}
