package estapi

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseDate(t *testing.T) {
	good := map[string]Date{
		"2026-11-20": {2026, time.November, 20},
		"2028-02-29": {2028, time.February, 29},
	}
	for s, want := range good {
		got, err := ParseDate(s)
		if err != nil || got != want || got.String() != s {
			t.Errorf("ParseDate(%q) = %v, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "2026-1-20", "2026/11/20", "2027-02-29", "2026-13-01", "1899-12-31", "20261120xx", "2026-11-2a"} {
		if _, err := ParseDate(s); !errors.Is(err, ErrBadDate) {
			t.Errorf("ParseDate(%q) err = %v, want ErrBadDate", s, err)
		}
	}
}

func TestDateArithmetic(t *testing.T) {
	d := Date{2026, time.December, 30}
	if got := d.AddDays(3); got != (Date{2027, time.January, 2}) {
		t.Errorf("AddDays = %v", got)
	}
	if got := (Date{2026, time.January, 31}).AddMonths(12); got != (Date{2027, time.January, 31}) {
		t.Errorf("AddMonths = %v", got)
	}
	if !d.Before(d.AddDays(1)) || d.Before(d) || !d.AddDays(1).After(d) {
		t.Error("Before/After wrong")
	}
	if d.Weekday() != time.Wednesday {
		t.Errorf("Weekday = %v", d.Weekday())
	}
	hon, err := time.LoadLocation("Pacific/Honolulu")
	if err != nil {
		t.Skip("no tz data")
	}
	// 2026-11-21 05:00 UTC is still 2026-11-20 in Honolulu (UTC-10).
	at := time.Date(2026, time.November, 21, 5, 0, 0, 0, time.UTC)
	if got := DateOf(at, hon); got != (Date{2026, time.November, 20}) {
		t.Errorf("DateOf = %v", got)
	}
	if got := DateOf(at, nil); got != (Date{2026, time.November, 21}) {
		t.Errorf("DateOf UTC = %v", got)
	}
}

// Synthetic NPIs. The check digit is the Luhn digit over "80840" + the first
// nine digits. For 123456789: the digits of 80840123456789 from the right,
// doubling the 1st, 3rd, ...: 9→18→9, 8, 7→14→5, 6, 5→10→1, 4, 3→6, 2,
// 1→2, 0, 4→8, 8, 0→0, 8 = 9+8+5+6+1+4+6+2+2+0+8+8+0+8 = 67; (10-7)%10 = 3.
// So 1234567893 is valid (it is also CMS's published example). The same
// rule gives 1000000004 and 1999999992.
var validNPIs = []string{"1234567893", "1000000004", "1999999992"}

func TestValidNPI(t *testing.T) {
	for _, s := range validNPIs {
		if !ValidNPI(s) {
			t.Errorf("ValidNPI(%q) = false", s)
		}
	}
	for _, s := range []string{"", "123456789", "12345678930", "123456789X", "1234567890", "1234567894", "abcdefghij"} {
		if ValidNPI(s) {
			t.Errorf("ValidNPI(%q) = true", s)
		}
	}
}

func TestValidICD10CM(t *testing.T) {
	for _, s := range []string{"F41.1", "F32.A", "F43.10", "Z63.0", "F41", "F4310", "R45.851", "F90.0"} {
		if !ValidICD10CM(s) {
			t.Errorf("ValidICD10CM(%q) = false", s)
		}
	}
	for _, s := range []string{"", "F4", "f41.1", "41.1", "FF1.1", "F41.", "F41.12345", "F41-1", "F4123456", "F41.1 "} {
		if ValidICD10CM(s) {
			t.Errorf("ValidICD10CM(%q) = true", s)
		}
	}
}

func TestValidServiceCode(t *testing.T) {
	for _, s := range []string{"90837", "90834", "90791", "1234F", "0001U", "0042T", "G0444", "H0004"} {
		if !ValidServiceCode(s) {
			t.Errorf("ValidServiceCode(%q) = false", s)
		}
	}
	for _, s := range []string{"", "9083", "908370", "W1234", "1234A", "g0444", "9083 "} {
		if ValidServiceCode(s) {
			t.Errorf("ValidServiceCode(%q) = true", s)
		}
	}
}

func goodLine() ServiceLine {
	return ServiceLine{
		DateOfService:  Date{2026, time.December, 1},
		Code:           "90837",
		Modifiers:      []string{"95"},
		Units:          1,
		ChargeCents:    15000,
		PlaceOfService: "10",
		DiagPointers:   []int{1, 2},
		RenderingNPI:   "1234567893",
	}
}

func TestServiceLineValidate(t *testing.T) {
	if err := goodLine().Validate(2); err != nil {
		t.Fatalf("good line: %v", err)
	}
	cases := []struct {
		name  string
		mod   func(*ServiceLine)
		diags int
		want  error
	}{
		{"bad date", func(l *ServiceLine) { l.DateOfService = Date{} }, 2, ErrLineDate},
		{"bad code", func(l *ServiceLine) { l.Code = "SYNTH" }, 2, ErrLineCode},
		{"five modifiers", func(l *ServiceLine) { l.Modifiers = []string{"95", "GT", "59", "25", "XE"} }, 2, ErrLineModifiers},
		{"lower modifier", func(l *ServiceLine) { l.Modifiers = []string{"gt"} }, 2, ErrLineModifiers},
		{"zero units", func(l *ServiceLine) { l.Units = 0 }, 2, ErrLineUnits},
		{"100 units", func(l *ServiceLine) { l.Units = 100 }, 2, ErrLineUnits},
		{"negative charge", func(l *ServiceLine) { l.ChargeCents = -1 }, 2, ErrLineCharge},
		{"huge charge", func(l *ServiceLine) { l.ChargeCents = MaxChargeCents + 1 }, 2, ErrLineCharge},
		{"pos letters", func(l *ServiceLine) { l.PlaceOfService = "1A" }, 2, ErrLinePOS},
		{"pointer past list", func(l *ServiceLine) { l.DiagPointers = []int{3} }, 2, ErrLinePointers},
		{"pointer zero", func(l *ServiceLine) { l.DiagPointers = []int{0} }, 2, ErrLinePointers},
		{"pointer repeat", func(l *ServiceLine) { l.DiagPointers = []int{1, 1} }, 2, ErrLinePointers},
		{"five pointers", func(l *ServiceLine) { l.DiagPointers = []int{1, 2, 3, 4, 5} }, 5, ErrLinePointers},
		{"bad npi", func(l *ServiceLine) { l.RenderingNPI = "1234567890" }, 2, ErrLineNPI},
		{"13 diagnoses", func(l *ServiceLine) {}, 13, ErrDiagnosisCount},
	}
	for _, c := range cases {
		l := goodLine()
		c.mod(&l)
		err := l.Validate(c.diags)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "SYNTH") || strings.Contains(err.Error(), "1234567890")) {
			t.Errorf("%s: error text carries a value: %q", c.name, err)
		}
	}
	l := goodLine()
	l.RenderingNPI = ""
	l.DiagPointers = nil
	if err := l.Validate(0); err != nil {
		t.Errorf("empty NPI and pointers: %v", err)
	}
	l.Units = 3
	if l.TotalCents() != 45000 {
		t.Errorf("TotalCents = %d", l.TotalCents())
	}
}

func TestNotFoundCarriesNoData(t *testing.T) {
	if ErrNotFound.Error() != "not_found" {
		t.Errorf("ErrNotFound = %q", ErrNotFound.Error())
	}
}
