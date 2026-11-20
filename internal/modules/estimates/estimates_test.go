package estimates

import (
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/estimates/estapi"
)

const (
	synthClient    = "5f0c2d3e-0000-4000-8000-000000000001"
	synthClinician = "5f0c2d3e-0000-4000-8000-0000000000c1"
	synthName      = "SYNTH Avery Quill"
)

func line(code string, units int, cents int64, ptr ...int) estapi.ServiceLine {
	return estapi.ServiceLine{
		DateOfService: day(2026, 12, 1), Code: code, Units: units, ChargeCents: cents,
		PlaceOfService: "11", DiagPointers: ptr, RenderingNPI: "1234567893",
	}
}

func goodGFE() GFE {
	sched := day(2026, 12, 1)
	return GFE{
		ID: "5f0c2d3e-0000-4000-8000-0000000000a1", TenantID: "5f0c2d3e-0000-4000-8000-0000000000f1",
		ClientRef: synthClient, ClientName: synthName, ClientDOB: day(1990, 4, 2),
		PrimaryService: "Individual therapy, weekly", ScheduledOn: &sched,
		Recurring: &RecurringScope{Every: "week", Count: 12, From: day(2026, 12, 1), To: day(2027, 2, 16)},
		Diagnoses: []string{"F41.1", "Z63.0"},
		Lines: []GFELine{
			{RenderingClinicianID: synthClinician, Label: "Individual therapy, 53+ minutes", Line: line("90837", 12, 15000, 1, 2)},
			{RenderingClinicianID: synthClinician, Label: "Intake assessment", Line: line("90791", 1, 20000, 1)},
		},
		Status: Draft, Synthetic: true,
	}
}

func TestTransition(t *testing.T) {
	ok := [][2]GFEStatus{{Draft, Issued}, {Issued, Superseded}}
	for _, p := range ok {
		if err := Transition(p[0], p[1]); err != nil {
			t.Errorf("%v->%v: %v", p[0], p[1], err)
		}
	}
	bad := [][2]GFEStatus{{Draft, Superseded}, {Issued, Draft}, {Superseded, Issued}, {Issued, Issued}, {"x", Issued}}
	for _, p := range bad {
		if !errors.Is(Transition(p[0], p[1]), ErrInvalidTransition) {
			t.Errorf("%v->%v allowed", p[0], p[1])
		}
	}
}

func TestRecurringScope(t *testing.T) {
	r := RecurringScope{Every: "week", Count: 52, From: day(2026, 12, 1), To: day(2027, 12, 1)}
	if err := r.Validate(); err != nil {
		t.Errorf("exactly 12 months: %v", err)
	}
	r.To = day(2027, 12, 2)
	if !errors.Is(r.Validate(), ErrRecurring) {
		t.Error("12 months and a day allowed")
	}
	for _, bad := range []RecurringScope{
		{Every: "day", Count: 1, From: day(2026, 1, 1), To: day(2026, 2, 1)},
		{Every: "week", Count: 0, From: day(2026, 1, 1), To: day(2026, 2, 1)},
		{Every: "week", Count: 61, From: day(2026, 1, 1), To: day(2026, 2, 1)},
		{Every: "month", Count: 2, From: day(2026, 2, 1), To: day(2026, 1, 1)},
	} {
		if !errors.Is(bad.Validate(), ErrRecurring) {
			t.Errorf("allowed %+v", bad)
		}
	}
}

func TestGFEValidateForIssue(t *testing.T) {
	g := goodGFE()
	if err := g.ValidateForIssue(); err != nil {
		t.Fatalf("good GFE: %v", err)
	}
	if g.TotalCents() != 12*15000+20000 {
		t.Errorf("TotalCents = %d", g.TotalCents())
	}
	cases := []struct {
		name string
		mod  func(*GFE)
		want error
	}{
		{"client ref", func(g *GFE) { g.ClientRef = "SYNTH" }, ErrClientRef},
		{"empty name", func(g *GFE) { g.ClientName = "  " }, ErrClientName},
		{"long name", func(g *GFE) { g.ClientName = strings.Repeat("S", 201) }, ErrClientName},
		{"dob", func(g *GFE) { g.ClientDOB = estapi.Date{} }, ErrClientDOB},
		{"primary service", func(g *GFE) { g.PrimaryService = "" }, ErrPrimaryService},
		{"no lines", func(g *GFE) { g.Lines = nil }, ErrLineCount},
		{"bad diagnosis", func(g *GFE) { g.Diagnoses = []string{"SYNTH1"} }, ErrDiagnoses},
		{"repeat diagnosis", func(g *GFE) { g.Diagnoses = []string{"F41.1", "F41.1"} }, ErrDiagnoses},
		{"13 diagnoses", func(g *GFE) {
			g.Diagnoses = nil
			for i := 0; i < 13; i++ {
				g.Diagnoses = append(g.Diagnoses, "F4"+string(rune('0'+i%10))+"."+string(rune('A'+i)))
			}
		}, ErrDiagnoses},
		{"clinician", func(g *GFE) { g.Lines[0].RenderingClinicianID = "" }, ErrClinician},
		{"label", func(g *GFE) { g.Lines[0].Label = "" }, ErrLabel},
		{"pointer past list", func(g *GFE) { g.Diagnoses = g.Diagnoses[:1] }, estapi.ErrLinePointers},
		{"recurring over 12 months", func(g *GFE) { g.Recurring.To = day(2027, 12, 2) }, ErrRecurring},
	}
	for _, c := range cases {
		g := goodGFE()
		c.mod(&g)
		err := g.ValidateForIssue()
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), "SYNTH") || strings.Contains(err.Error(), "F41")) {
			t.Errorf("%s: error text carries a value: %q", c.name, err)
		}
	}
}

func goodSuperbill() Superbill {
	at := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	return Superbill{
		ClientRef: synthClient, ClientName: synthName, ClientDOB: day(1990, 4, 2),
		ClientAddress: "1 SYNTH Lane, Testville, ST 00000",
		PeriodFrom:    day(2026, 12, 1), PeriodTo: day(2026, 12, 31),
		Diagnoses: []string{"F41.1"},
		Lines: []SuperbillLine{
			{Label: "Individual therapy, 53+ minutes", Line: line("90837", 1, 15000, 1), PaidCents: 15000},
			{Label: "Individual therapy, 53+ minutes", Line: line("90837", 1, 15000, 1), PaidCents: 5000},
		},
		IssuedAt: &at, Synthetic: true,
	}
}

func TestSuperbillValidateForIssue(t *testing.T) {
	s := goodSuperbill()
	if err := s.ValidateForIssue(); err != nil {
		t.Fatalf("good superbill: %v", err)
	}
	if s.TotalCents() != 30000 || s.TotalPaidCents() != 20000 {
		t.Errorf("totals %d %d", s.TotalCents(), s.TotalPaidCents())
	}
	cases := []struct {
		name string
		mod  func(*Superbill)
		want error
	}{
		{"address", func(s *Superbill) { s.ClientAddress = "" }, ErrClientAddress},
		{"period reversed", func(s *Superbill) { s.PeriodTo = day(2026, 11, 30) }, ErrPeriod},
		{"line outside period", func(s *Superbill) { s.Lines[0].Line.DateOfService = day(2027, 1, 2) }, ErrPeriod},
		{"overpaid", func(s *Superbill) { s.Lines[0].PaidCents = 15001 }, ErrPaid},
		{"negative paid", func(s *Superbill) { s.Lines[0].PaidCents = -1 }, ErrPaid},
		{"no lines", func(s *Superbill) { s.Lines = nil }, ErrLineCount},
	}
	for _, c := range cases {
		s := goodSuperbill()
		c.mod(&s)
		if err := s.ValidateForIssue(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestFeeEntryValidate(t *testing.T) {
	f := FeeEntry{AppointmentTypeID: synthClinician, Code: "90837", Label: "Individual therapy, 53+ minutes", PriceCents: 15000, DefaultUnits: 1, Active: true}
	if err := f.Validate(); err != nil {
		t.Fatalf("good: %v", err)
	}
	for name, c := range map[string]struct {
		mod  func(*FeeEntry)
		want error
	}{
		"type":  {func(f *FeeEntry) { f.AppointmentTypeID = "x" }, ErrAppointment},
		"code":  {func(f *FeeEntry) { f.Code = "9083" }, ErrCode},
		"label": {func(f *FeeEntry) { f.Label = "" }, ErrLabel},
		"price": {func(f *FeeEntry) { f.PriceCents = -5 }, ErrPrice},
		"units": {func(f *FeeEntry) { f.DefaultUnits = 0 }, ErrUnits},
	} {
		g := f
		c.mod(&g)
		if err := g.Validate(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBillingIdentityValidate(t *testing.T) {
	b := BillingIdentity{LegalName: "SYNTH Counseling LLC", NPI: "1000000004", TIN: "00-0000001",
		AddressLine1: "1 SYNTH Way", City: "Testville", State: "ST", Postal: "00000-0001", DefaultPOS: "11"}
	if err := b.Validate(); err != nil {
		t.Fatalf("good: %v", err)
	}
	if NormalizeTIN("00-0000001") != "000000001" || NormalizeTIN("000000001") != "000000001" || NormalizeTIN("0-00000001") != "" || NormalizeTIN("00000000a") != "" {
		t.Error("NormalizeTIN wrong")
	}
	for name, c := range map[string]struct {
		mod  func(*BillingIdentity)
		want error
	}{
		"name":   {func(b *BillingIdentity) { b.LegalName = "" }, ErrRequired},
		"npi":    {func(b *BillingIdentity) { b.NPI = "1000000005" }, ErrNPI},
		"tin":    {func(b *BillingIdentity) { b.TIN = "12345" }, ErrTIN},
		"state":  {func(b *BillingIdentity) { b.State = "st" }, ErrState},
		"postal": {func(b *BillingIdentity) { b.Postal = "0000" }, ErrPostal},
		"pos":    {func(b *BillingIdentity) { b.DefaultPOS = "1" }, ErrPOS},
	} {
		g := b
		c.mod(&g)
		err := g.Validate()
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "0000") {
			t.Errorf("%s: error carries a value", name)
		}
	}
}

func TestClinicianBillingValidate(t *testing.T) {
	c := ClinicianBilling{UserID: synthClinician, NPI: "1999999992", LicenceType: "LPC", LicenceState: "ST", Taxonomy: "101YP2500X"}
	if err := c.Validate(); err != nil {
		t.Fatalf("good: %v", err)
	}
	c.Taxonomy = "101YP2500"
	if !errors.Is(c.Validate(), ErrTaxonomy) {
		t.Error("bad taxonomy allowed")
	}
	c.Taxonomy = ""
	c.NPI = "1999999991"
	if !errors.Is(c.Validate(), ErrNPI) {
		t.Error("bad NPI allowed")
	}
}
