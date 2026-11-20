package claims_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/phiguard"
)

func TestFixturesAreValid(t *testing.T) {
	if err := claimfixtures.Claim().Validate(); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := claimfixtures.Payer().Validate(); err != nil {
		t.Fatalf("payer: %v", err)
	}
	if err := claimfixtures.Coverage().Validate(); err != nil {
		t.Fatalf("coverage: %v", err)
	}
}

func TestNPI(t *testing.T) {
	// 1234567893 is the worked example in the CMS NPI check-digit paper.
	for _, ok := range []string{"1234567893", claimfixtures.RenderingNPI, claimfixtures.BillingNPI} {
		if !claims.ValidNPI(ok) {
			t.Errorf("ValidNPI(%q) = false", ok)
		}
	}
	for _, bad := range []string{"1234567890", "123456789", "12345678931", "123456789X", "", "abcdefghij"} {
		if claims.ValidNPI(bad) {
			t.Errorf("ValidNPI(%q) = true", bad)
		}
	}
	// Every wrong check digit fails.
	for d := byte('0'); d <= '9'; d++ {
		if d == '3' {
			continue
		}
		if claims.ValidNPI("123456789" + string(d)) {
			t.Errorf("wrong check digit %c accepted", d)
		}
	}
	if _, ok := claims.NPICheckDigit("12345678"); ok {
		t.Error("short stem accepted")
	}
}

func TestCodeShapes(t *testing.T) {
	type c struct {
		f    func(string) bool
		good []string
		bad  []string
	}
	for name, tc := range map[string]c{
		"icd10":     {claims.ValidICD10, []string{"F41.1", "F411", "F32.A", "Z63.72", "F10.20", "U07.1", "F99"}, []string{"", "41.1", "F4", "f41.1", "F41.11111", "F41..1", "F41.", "F4-1"}},
		"procedure": {claims.ValidProcedure, []string{"90837", "90785", "0001F", "0591T", "H0031", "G0444"}, []string{"", "9083", "908377", "W1234", "90837A", "h0031"}},
		"modifier":  {claims.ValidModifier, []string{"95", "GT", "HO", "59"}, []string{"", "9", "959", "g t"}},
		"pos":       {claims.ValidPlaceOfService, []string{"11", "02", "10"}, []string{"", "1", "111", "AA"}},
		"taxonomy":  {claims.ValidTaxonomy, []string{"101YM0800X", "261QM0801X", "103T00000X"}, []string{"", "101YM0800", "101YM0800Y", "101ym0800x"}},
		"carc":      {claims.ValidCARC, []string{"1", "45", "253", "A1", "B13"}, []string{"", "1234", "a1", "AB"}},
	} {
		for _, g := range tc.good {
			if !tc.f(g) {
				t.Errorf("%s: %q rejected", name, g)
			}
		}
		for _, b := range tc.bad {
			if tc.f(b) {
				t.Errorf("%s: %q accepted", name, b)
			}
		}
	}
	if claims.NormalizeICD10("F41.1") != "F411" {
		t.Error("NormalizeICD10")
	}
}

type mutation struct {
	name  string
	field string
	f     func(*claims.Claim)
}

func claimMutations() []mutation {
	return []mutation{
		{"bad id", "id", func(c *claims.Claim) { c.ID = "SYNTH-not-a-uuid" }},
		{"upper uuid", "tenant_id", func(c *claims.Claim) { c.TenantID = strings.ToUpper(c.TenantID) }},
		{"client", "client_ref", func(c *claims.Claim) { c.ClientRef = "" }},
		{"payer ref", "payer_ref", func(c *claims.Claim) { c.PayerRef = "x" }},
		{"rendering user", "rendering.user_ref", func(c *claims.Claim) { c.Rendering.UserRef = "SYNTH" }},
		{"billing user", "billing.user_ref", func(c *claims.Claim) { c.Billing.UserRef = claimfixtures.Clinician }},
		{"rendering npi", "rendering.npi", func(c *claims.Claim) { c.Rendering.NPI = "1234567890" }},
		{"billing npi", "billing.npi", func(c *claims.Claim) { c.Billing.NPI = "" }},
		{"taxonomy", "rendering.taxonomy", func(c *claims.Claim) { c.Rendering.Taxonomy = "SYNTH" }},
		{"payer id", "payer_id", func(c *claims.Claim) { c.PayerID = "SYNTH*01" }},
		{"member id", "member_id", func(c *claims.Claim) { c.MemberID = "SYNTH~M" }},
		{"relationship", "relationship", func(c *claims.Claim) { c.Relationship = "cousin" }},
		{"frequency", "frequency", func(c *claims.Claim) { c.Frequency = "" }},
		{"original ref on original", "original_ref", func(c *claims.Claim) { c.OriginalRef = "SYNTHPCN1" }},
		{"no original ref on replacement", "original_ref", func(c *claims.Claim) { c.Frequency = claims.FrequencyReplacement }},
		{"status", "status", func(c *claims.Claim) { c.Status = "lost" }},
		{"no diagnoses", "diagnoses", func(c *claims.Claim) { c.Diagnoses = nil }},
		{"13 diagnoses", "diagnoses", func(c *claims.Claim) {
			c.Diagnoses = []string{"F411", "F331", "F431", "F432", "F410", "F419", "F320", "F321", "F322", "F323", "F324", "F325", "F329"}
		}},
		{"bad icd", "diagnoses[1]", func(c *claims.Claim) { c.Diagnoses[1] = "SYNTH" }},
		{"dup icd", "diagnoses[1]", func(c *claims.Claim) { c.Diagnoses[1] = "F411" }},
		{"no lines", "lines", func(c *claims.Claim) { c.Lines = nil; c.TotalCents = 0 }},
		{"date with time", "lines[0].service_date", func(c *claims.Claim) { c.Lines[0].ServiceDate = c.Lines[0].ServiceDate.Add(time.Hour) }},
		{"date not utc", "lines[0].service_date", func(c *claims.Claim) {
			c.Lines[0].ServiceDate = time.Date(2026, 11, 2, 0, 0, 0, 0, time.FixedZone("SYNTH", 0))
		}},
		{"code", "lines[0].code", func(c *claims.Claim) { c.Lines[0].Code = "SYNTH" }},
		{"5 modifiers", "lines[0].modifiers", func(c *claims.Claim) { c.Lines[0].Modifiers = []string{"95", "GT", "HO", "59", "25"} }},
		{"bad modifier", "lines[0].modifiers", func(c *claims.Claim) { c.Lines[0].Modifiers = []string{"9"} }},
		{"zero units", "lines[1].units", func(c *claims.Claim) { c.Lines[1].Units = 0 }},
		{"zero charge", "lines[1].charge_cents", func(c *claims.Claim) {
			c.Lines[1].ChargeCents = 0
			c.TotalCents = c.Total()
		}},
		{"huge charge", "lines[1].charge_cents", func(c *claims.Claim) {
			c.Lines[1].ChargeCents = claims.MaxLineChargeCents + 1
			c.TotalCents = c.Total()
		}},
		{"pos", "lines[0].place_of_service", func(c *claims.Claim) { c.Lines[0].PlaceOfService = "1" }},
		{"no pointers", "lines[0].diag_pointers", func(c *claims.Claim) { c.Lines[0].DiagPointers = nil }},
		{"pointer out of range", "lines[0].diag_pointers", func(c *claims.Claim) { c.Lines[0].DiagPointers = []int{3} }},
		{"pointer zero", "lines[0].diag_pointers", func(c *claims.Claim) { c.Lines[0].DiagPointers = []int{0} }},
		{"dup pointer", "lines[0].diag_pointers", func(c *claims.Claim) { c.Lines[0].DiagPointers = []int{1, 1} }},
		{"5 pointers", "lines[0].diag_pointers", func(c *claims.Claim) { c.Lines[0].DiagPointers = []int{1, 2, 1, 2, 1} }},
		{"total mismatch", "total_cents", func(c *claims.Claim) { c.TotalCents++ }},
		{"not synthetic", "synthetic", func(c *claims.Claim) { c.Synthetic = false }},
	}
}

func TestClaimValidateNamesTheField(t *testing.T) {
	for _, m := range claimMutations() {
		c := claimfixtures.Claim()
		m.f(&c)
		err := c.Validate()
		if !errors.Is(err, claims.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", m.name, err)
			continue
		}
		if !strings.Contains(err.Error(), "field "+m.field+":") {
			t.Errorf("%s: err %q does not name %s", m.name, err, m.field)
		}
	}
}

func TestReplacementWithRefIsValid(t *testing.T) {
	c := claimfixtures.Claim()
	c.Frequency = claims.FrequencyVoid
	c.OriginalRef = "SYNTHPCN0001"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

// sensitiveValues are the P1+ values of the fixture claim and every bad value
// the mutations use, as they could appear in text.
func sensitiveValues() []string {
	c := claimfixtures.Claim()
	return []string{
		c.ClientRef, c.Rendering.NPI, c.Rendering.UserRef, c.PayerRef, c.PayerID, c.MemberID,
		"F41.1", "F33.1", "F411", "90837", "90785", "15000", "2550", "17550",
		"SYNTH-not-a-uuid", "SYNTH*01", "SYNTH~M", "SYNTHPCN1", "cousin", "lost",
	}
}

// TestErrorsAndLogsCarryNoP1Value proves the validation errors never carry a
// value, and that logging them through the PHI guard's handler leaves no P1+
// value in the output either.
func TestErrorsAndLogsCarryNoP1Value(t *testing.T) {
	claims.RegisterFields()
	var buf bytes.Buffer
	logger := slog.New(phiguard.NewAllowHandler(slog.NewJSONHandler(&buf, nil), claims.LogAllowList()...))
	for _, m := range claimMutations() {
		c := claimfixtures.Claim()
		m.f(&c)
		err := c.Validate()
		if err == nil {
			t.Fatalf("%s: no error", m.name)
		}
		for _, v := range sensitiveValues() {
			if strings.Contains(err.Error(), v) {
				t.Errorf("%s: error text carries a value", m.name)
			}
		}
		if ce := phiguard.ClientOf(err); ce.Code != phiguard.ErrInternal || ce.Error() != "internal" {
			t.Errorf("%s: client error = %q", m.name, ce.Error())
		}
		// A careless caller logs the claim fields by their registered names
		// alongside the error; P1+ keys must not reach the output.
		logger.Info("claims.validate",
			slog.String("claims.claim.member_id", c.MemberID),
			slog.String("claims.claim.client_ref", c.ClientRef),
			slog.Any("claims.claim.diagnoses", c.Diagnoses),
			slog.String("claims.service_line.code", claimfixtures.Claim().Lines[0].Code),
			slog.String("claims.claim.status", string(c.Status)))
	}
	out := buf.String()
	for _, v := range []string{claimfixtures.MemberID, claimfixtures.ClientID, "F41.1", "90837"} {
		if strings.Contains(out, v) {
			t.Errorf("log output carries a P1+ value")
		}
	}
}

func TestPayerAndCoverageValidate(t *testing.T) {
	p := claimfixtures.Payer()
	p.Name = "SYNTH*PLAN"
	if err := p.Validate(); !errors.Is(err, claims.ErrInvalid) {
		t.Errorf("payer name with separator: %v", err)
	}
	p = claimfixtures.Payer()
	p.Synthetic = false
	if err := p.Validate(); err == nil {
		t.Error("non-synthetic payer accepted")
	}
	cv := claimfixtures.Coverage()
	end := claimfixtures.Date(2025, 12, 31)
	cv.EffectiveTo = &end
	if err := cv.Validate(); err == nil || !strings.Contains(err.Error(), "effective_to") {
		t.Errorf("end before start: %v", err)
	}
	cv = claimfixtures.Coverage()
	cv.Priority = "tertiary"
	if err := cv.Validate(); err == nil {
		t.Error("bad priority accepted")
	}
	cv = claimfixtures.Coverage()
	cv.EffectiveFrom = cv.EffectiveFrom.Add(time.Minute)
	if err := cv.Validate(); err == nil {
		t.Error("from with time accepted")
	}
}

func TestLogAllowListHoldsNoP1Field(t *testing.T) {
	claims.RegisterFields()
	for _, k := range claims.LogAllowList() {
		if c, ok := phiguard.ClassOf(k); ok && c != phiguard.P0 {
			t.Errorf("allow-list key %q is %v", k, c)
		}
	}
	found := false
	for _, k := range claims.LogAllowList() {
		found = found || k == "claims.claim.status"
	}
	if !found {
		t.Error("claims.claim.status missing from the allow-list")
	}
}
