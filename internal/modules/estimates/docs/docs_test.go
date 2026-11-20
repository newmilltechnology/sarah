package docs

import (
	"bytes"
	"errors"
	"flag"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	clinicianA = "5f0c2d3e-0000-4000-8000-0000000000c1"
	clinicianB = "5f0c2d3e-0000-4000-8000-0000000000c2"
)

func day(y int, m time.Month, d int) estapi.Date { return estapi.Date{Year: y, Month: m, Day: d} }

func synthClinic(t *testing.T) Clinic {
	t.Helper()
	c, err := ClinicFrom(estimates.BillingIdentity{
		LegalName: "SYNTH Counseling LLC", NPI: "1000000004", TIN: "000000001",
		AddressLine1: "1 SYNTH Way", AddressLine2: "Suite 2", City: "Testville", State: "ST", Postal: "00000",
		Phone: "555-0100", DefaultPOS: "11",
	})
	if err != nil {
		t.Fatalf("ClinicFrom: %v", err)
	}
	return c
}

func synthProviders() map[string]Provider {
	return map[string]Provider{
		clinicianA: {ID: clinicianA, Name: "SYNTH Robin Ash", NPI: "1234567893", LicenceType: "LPC", LicenceState: "ST"},
		clinicianB: {ID: clinicianB, Name: "SYNTH Jordan Birch", NPI: "1999999992", LicenceType: "LCSW", LicenceState: "ST"},
	}
}

func synthGFE() estimates.GFE {
	sched := day(2026, 12, 1)
	line := func(code string, units int, cents int64, ptr ...int) estapi.ServiceLine {
		return estapi.ServiceLine{DateOfService: sched, Code: code, Units: units, ChargeCents: cents, PlaceOfService: "11", DiagPointers: ptr}
	}
	return estimates.GFE{
		ID: "5f0c2d3e-0000-4000-8000-0000000000a1", ClientRef: "5f0c2d3e-0000-4000-8000-000000000001",
		ClientName: "SYNTH Avery Quill", ClientDOB: day(1990, 4, 2),
		PrimaryService: "Individual therapy, weekly", ScheduledOn: &sched,
		Recurring: &estimates.RecurringScope{Every: "week", Count: 12, From: day(2026, 12, 1), To: day(2027, 2, 16)},
		Diagnoses: []string{"F41.1", "Z63.0"},
		Lines: []estimates.GFELine{
			{RenderingClinicianID: clinicianA, Label: "Individual therapy, 53+ minutes", Line: line("90837", 12, 15000, 1, 2)},
			{RenderingClinicianID: clinicianA, Label: "Intake assessment", Line: line("90791", 1, 20000, 1)},
		},
		Status: estimates.Draft, Synthetic: true,
	}
}

func synthSuperbill() estimates.Superbill {
	l := func(d estapi.Date, npi string, paid int64) estimates.SuperbillLine {
		return estimates.SuperbillLine{
			Label: "Individual therapy, 53+ minutes", PaidCents: paid,
			Line: estapi.ServiceLine{DateOfService: d, Code: "90837", Modifiers: []string{"95"}, Units: 1, ChargeCents: 15000,
				PlaceOfService: "10", DiagPointers: []int{1}, RenderingNPI: npi},
		}
	}
	return estimates.Superbill{
		ID: "5f0c2d3e-0000-4000-8000-0000000000b1", ClientRef: "5f0c2d3e-0000-4000-8000-000000000001",
		ClientName: "SYNTH Avery Quill", ClientDOB: day(1990, 4, 2), ClientAddress: "9 SYNTH Lane, Testville, ST 00000",
		PeriodFrom: day(2026, 12, 1), PeriodTo: day(2026, 12, 31), Diagnoses: []string{"F41.1"},
		Lines: []estimates.SuperbillLine{
			l(day(2026, 12, 15), "1999999992", 15000),
			l(day(2026, 12, 1), "1234567893", 15000),
			l(day(2026, 12, 8), "1234567893", 5000),
		},
		Synthetic: true,
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (run with -update to create): %v", name, err)
	}
	// Golden files may be checked out with CRLF line endings on Windows.
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file; run go test -run %s -update and review the diff", name, t.Name())
	}
}

func TestGFEGoldenAndDeterministic(t *testing.T) {
	c := synthClinic(t)
	a, err := RenderGFE(synthGFE(), c, synthProviders(), day(2026, 11, 20))
	if err != nil {
		t.Fatalf("RenderGFE: %v", err)
	}
	b, err := RenderGFE(synthGFE(), c, synthProviders(), day(2026, 11, 20))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) || SHA256Hex(a) != SHA256Hex(b) || len(SHA256Hex(a)) != 64 {
		t.Error("rendering is not deterministic")
	}
	golden(t, "gfe.golden.html", a)
	s := string(a)
	for _, want := range []string{
		"Good Faith Estimate", "SYNTH Counseling LLC", "NPI: 1000000004", "TIN: 00-0000001",
		"Date of birth: April 2, 1990", "Scheduled for December 1, 2026",
		"This estimate covers 12 sessions, one every week, from December 1, 2026 to February 16, 2027.",
		"F41.1, Z63.0", "SYNTH Robin Ash, LPC ST", "$1,800.00", "$200.00", "$2,000.00",
		"None at this time.", "Issued November 20, 2026", "Estimate 5f0c2d3e",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("GFE lacks %q", want)
		}
	}
	separate := strings.Replace(strings.Replace(DisclaimerSeparate, "%s", c.LegalName, 1), "%s", c.Phone, 1)
	for _, d := range []string{separate, DisclaimerOther, DisclaimerEstimate, DisclaimerDispute, DisclaimerContract, DisclaimerKeep} {
		if !strings.Contains(s, template.HTMLEscapeString(d)) {
			t.Errorf("GFE lacks the disclaimer starting %q", d[:40])
		}
	}
}

func TestSuperbillGolden(t *testing.T) {
	out, err := RenderSuperbill(synthSuperbill(), synthClinic(t), synthProviders(), day(2027, 1, 2))
	if err != nil {
		t.Fatalf("RenderSuperbill: %v", err)
	}
	golden(t, "superbill.golden.html", out)
	s := string(out)
	for _, want := range []string{
		"Superbill (statement for insurance reimbursement)", "Address: 9 SYNTH Lane", "December 1, 2026 to December 31, 2026",
		"Total charges", "$450.00", "$350.00", "$100.00", SuperbillNote, "Statement 5f0c2d3e",
		"SYNTH Jordan Birch, NPI 1999999992",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("superbill lacks %q", want)
		}
	}
	// Rows are sorted by date of service.
	i1, i8, i15 := strings.Index(s, "December 1, 2026</td>"), strings.Index(s, "December 8, 2026</td>"), strings.Index(s, "December 15, 2026</td>")
	if !(i1 >= 0 && i1 < i8 && i8 < i15) {
		t.Errorf("rows not in date order: %d %d %d", i1, i8, i15)
	}
}

func TestNoNewMillMarksAndNothingExternal(t *testing.T) {
	c := synthClinic(t)
	g, err := RenderGFE(synthGFE(), c, synthProviders(), day(2026, 11, 20))
	if err != nil {
		t.Fatal(err)
	}
	sb, err := RenderSuperbill(synthSuperbill(), c, synthProviders(), day(2027, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string][]byte{"gfe": g, "superbill": sb} {
		low := strings.ToLower(string(doc))
		for _, banned := range []string{"new mill", "newmill", "bedstone", "<script", "http://", "https://", "<link", "<img", "src=", "@import", "url("} {
			if strings.Contains(low, banned) {
				t.Errorf("%s contains %q", name, banned)
			}
		}
	}
}

func TestEscaping(t *testing.T) {
	g := synthGFE()
	g.ClientName = "SYNTH <b>Test</b> & Co"
	out, err := RenderGFE(g, synthClinic(t), synthProviders(), day(2026, 11, 20))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "<b>Test</b>") || !strings.Contains(string(out), "SYNTH &lt;b&gt;Test&lt;/b&gt; &amp; Co") {
		t.Error("client name was not escaped")
	}
}

func TestRefusals(t *testing.T) {
	c := synthClinic(t)
	bad := synthGFE()
	bad.Lines = nil
	if out, err := RenderGFE(bad, c, synthProviders(), day(2026, 11, 20)); !errors.Is(err, ErrNotReady) || out != nil {
		t.Errorf("invalid GFE: %v", err)
	}
	if out, err := RenderGFE(synthGFE(), c, map[string]Provider{}, day(2026, 11, 20)); !errors.Is(err, ErrUnknownProvider) || out != nil {
		t.Errorf("missing provider: %v", err)
	}
	if _, err := RenderGFE(synthGFE(), c, synthProviders(), estapi.Date{}); !errors.Is(err, ErrNotReady) {
		t.Errorf("no issue date: %v", err)
	}
	sb := synthSuperbill()
	sb.Lines[0].Line.RenderingNPI = "1000000004"
	if out, err := RenderSuperbill(sb, c, synthProviders(), day(2027, 1, 2)); !errors.Is(err, ErrUnknownProvider) || out != nil {
		t.Errorf("superbill with an unknown NPI: %v", err)
	}
	if _, err := ClinicFrom(estimates.BillingIdentity{LegalName: "SYNTH"}); !errors.Is(err, ErrClinic) {
		t.Errorf("bad clinic: %v", err)
	}
}

func TestMoneyAndDates(t *testing.T) {
	for cents, want := range map[int64]string{0: "$0.00", 5: "$0.05", 15000: "$150.00", 123456789: "$1,234,567.89", -2500: "-$25.00", 100000: "$1,000.00"} {
		if got := Money(cents); got != want {
			t.Errorf("Money(%d) = %q, want %q", cents, got, want)
		}
	}
	if got := LongDate(day(2026, 11, 20)); got != "November 20, 2026" {
		t.Errorf("LongDate = %q", got)
	}
}
