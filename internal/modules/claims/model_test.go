package claims

import (
	"reflect"
	"testing"
	"time"

	"newmill-platform/internal/phiguard"
)

// goPaths lists every exported field of t, descending into struct fields and
// pointers to structs that are not time.Time, as "Outer.Inner" paths in
// declaration order.
func goPaths(t reflect.Type, parent string) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		path := f.Name
		if parent != "" {
			path = parent + "." + f.Name
		}
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Time{}) {
			out = append(out, goPaths(ft, path)...)
			continue
		}
		out = append(out, path)
	}
	return out
}

func TestFieldTablesCoverEveryExportedField(t *testing.T) {
	types := map[string]reflect.Type{
		"claim.":        reflect.TypeOf(Claim{}),
		"service_line.": reflect.TypeOf(ServiceLine{}),
		"remittance.":   reflect.TypeOf(Remittance{}),
		"adjustment.":   reflect.TypeOf(Adjustment{}),
		"line_payment.": reflect.TypeOf(LinePayment{}),
		"payer.":        reflect.TypeOf(Payer{}),
		"coverage.":     reflect.TypeOf(Coverage{}),
	}
	if len(types) != len(specs) {
		t.Fatalf("specs has %d types, test knows %d", len(specs), len(types))
	}
	for _, s := range specs {
		typ, ok := types[s.segment]
		if !ok {
			t.Fatalf("specs segment %q has no type in the test", s.segment)
		}
		var got []string
		for _, f := range s.fields {
			got = append(got, f.goPath)
		}
		if want := goPaths(typ, ""); !reflect.DeepEqual(got, want) {
			t.Errorf("%s fields = %q, want %q", s.segment, got, want)
		}
	}
}

func TestManifestMatchesRegistry(t *testing.T) {
	RegisterFields()
	m := Manifest()
	if m.Name != "claims" || m.Version != "0.1.0" || m.Owner != "New Mill Technology" {
		t.Errorf("manifest identity = %q %q %q", m.Name, m.Version, m.Owner)
	}
	names := FieldNames()
	if len(names) != len(m.Fields) {
		t.Fatalf("FieldNames has %d, manifest %d", len(names), len(m.Fields))
	}
	for i, f := range m.Fields {
		if f.Name != names[i] {
			t.Errorf("field %d = %q, FieldNames %q", i, f.Name, names[i])
		}
		c, ok := phiguard.ClassOf(f.Name)
		if !ok || c != f.Class {
			t.Errorf("registry class of %q = %v (%v), manifest %v", f.Name, c, ok, f.Class)
		}
	}
	if len(m.OutsideServices) != 0 {
		t.Errorf("OutsideServices = %q, want none", m.OutsideServices)
	}
}

func TestClinicalFieldsAreP2(t *testing.T) {
	for _, name := range []string{
		"claims.claim.diagnoses", "claims.claim.lines", "claims.service_line.code",
		"claims.service_line.modifiers", "claims.service_line.diag_pointers",
		"claims.line_payment.code", "claims.remittance.lines",
	} {
		found := false
		for _, f := range Manifest().Fields {
			if f.Name == name {
				found = true
				if f.Class != phiguard.P2 {
					t.Errorf("%s class = %v, want P2", name, f.Class)
				}
			}
		}
		if !found {
			t.Errorf("%s missing from manifest", name)
		}
	}
}

func TestManifestReturnsACopy(t *testing.T) {
	a := Manifest()
	a.Fields[0].Name = "SYNTH-x"
	a.Events[0] = "SYNTH-x"
	b := Manifest()
	if b.Fields[0].Name == "SYNTH-x" || b.Events[0] == "SYNTH-x" {
		t.Fatal("Manifest shares slices with the caller")
	}
}

func TestTransitionAllowList(t *testing.T) {
	allowed := map[[2]Status]bool{
		{StatusDraft, StatusReady}:            true,
		{StatusReady, StatusDraft}:            true,
		{StatusReady, StatusSubmitted}:        true,
		{StatusSubmitted, StatusAccepted}:     true,
		{StatusSubmitted, StatusRejected}:     true,
		{StatusAccepted, StatusPaid}:          true,
		{StatusAccepted, StatusPartiallyPaid}: true,
		{StatusAccepted, StatusDenied}:        true,
		{StatusRejected, StatusDraft}:         true,
	}
	all := append(Statuses(), Status(""), Status("SYNTH-unknown"))
	n := 0
	for _, from := range all {
		for _, to := range all {
			err := Transition(from, to)
			if allowed[[2]Status{from, to}] {
				n++
				if err != nil {
					t.Errorf("Transition(%q, %q) = %v, want nil", from, to, err)
				}
			} else if err != ErrInvalidTransition {
				t.Errorf("Transition(%q, %q) = %v, want ErrInvalidTransition", from, to, err)
			}
		}
	}
	if n != len(allowed) {
		t.Errorf("checked %d allowed moves, want %d", n, len(allowed))
	}
	for _, s := range []Status{StatusPaid, StatusPartiallyPaid, StatusDenied} {
		for _, to := range Statuses() {
			if Transition(s, to) == nil {
				t.Errorf("%q is final but moves to %q", s, to)
			}
		}
	}
}

func TestEditableOnlyDraft(t *testing.T) {
	for _, s := range Statuses() {
		if s.Editable() != (s == StatusDraft) {
			t.Errorf("%q.Editable() = %v", s, s.Editable())
		}
	}
}

func TestX12Codes(t *testing.T) {
	for f, want := range map[Frequency]string{FrequencyOriginal: "1", FrequencyReplacement: "7", FrequencyVoid: "8"} {
		if got, ok := f.X12Code(); !ok || got != want {
			t.Errorf("%q.X12Code() = %q %v", f, got, ok)
		}
	}
	if _, ok := Frequency("x").X12Code(); ok {
		t.Error("unknown frequency has a code")
	}
	for r, want := range map[Relationship]string{RelationshipSelf: "18", RelationshipSpouse: "01", RelationshipChild: "19", RelationshipOther: "G8"} {
		if got, ok := r.X12Code(); !ok || got != want {
			t.Errorf("%q.X12Code() = %q %v", r, got, ok)
		}
	}
	if _, ok := Relationship("").X12Code(); ok {
		t.Error("empty relationship has a code")
	}
}

func TestGroupCodes(t *testing.T) {
	for _, g := range []GroupCode{"CO", "PR", "OA", "PI", "CR"} {
		if !g.Valid() {
			t.Errorf("%q not valid", g)
		}
	}
	for _, g := range []GroupCode{"", "co", "XX"} {
		if g.Valid() {
			t.Errorf("%q valid", g)
		}
	}
}

func TestClaimStatusForRemit(t *testing.T) {
	cases := []struct {
		r    Remittance
		want Status
	}{
		{Remittance{StatusCode: "1", ChargeCents: 10000, PaidCents: 8000, PatientRespCents: 2000}, StatusPaid},
		{Remittance{StatusCode: "1", ChargeCents: 10000, PaidCents: 6000, PatientRespCents: 2000}, StatusPartiallyPaid},
		{Remittance{StatusCode: "4", ChargeCents: 10000}, StatusDenied},
		{Remittance{StatusCode: "1", ChargeCents: 10000}, StatusDenied},
		{Remittance{StatusCode: "4", ChargeCents: 10000, PaidCents: 1}, StatusDenied},
	}
	for i, c := range cases {
		if got := ClaimStatusForRemit(c.r); got != c.want {
			t.Errorf("case %d: %q, want %q", i, got, c.want)
		}
	}
}

func TestCoverageActiveOn(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	c := Coverage{EffectiveFrom: from, EffectiveTo: &to}
	for at, want := range map[time.Time]bool{
		from.Add(-time.Second): false,
		from:                   true,
		to.Add(23 * time.Hour): true,
		to.Add(24 * time.Hour): false,
		time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC): true,
	} {
		if got := c.ActiveOn(at); got != want {
			t.Errorf("ActiveOn(%v) = %v, want %v", at, got, want)
		}
	}
	open := Coverage{EffectiveFrom: from}
	if !open.ActiveOn(time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("open-ended coverage not active later")
	}
}

func TestCloneSharesNothing(t *testing.T) {
	c := Claim{Diagnoses: []string{"F411"}, Lines: []ServiceLine{{Modifiers: []string{"95"}, DiagPointers: []int{1}}}}
	d := c.Clone()
	d.Diagnoses[0] = "X"
	d.Lines[0].Modifiers[0] = "X"
	d.Lines[0].DiagPointers[0] = 9
	if c.Diagnoses[0] != "F411" || c.Lines[0].Modifiers[0] != "95" || c.Lines[0].DiagPointers[0] != 1 {
		t.Fatal("Claim.Clone shares slices")
	}
	r := Remittance{Adjustments: []Adjustment{{Reason: "1"}}, Lines: []LinePayment{{Modifiers: []string{"95"}, Adjustments: []Adjustment{{Reason: "2"}}}}}
	s := r.Clone()
	s.Adjustments[0].Reason = "X"
	s.Lines[0].Modifiers[0] = "X"
	s.Lines[0].Adjustments[0].Reason = "X"
	if r.Adjustments[0].Reason != "1" || r.Lines[0].Modifiers[0] != "95" || r.Lines[0].Adjustments[0].Reason != "2" {
		t.Fatal("Remittance.Clone shares slices")
	}
}

func TestTotal(t *testing.T) {
	c := Claim{Lines: []ServiceLine{{ChargeCents: 15000}, {ChargeCents: 2550}}}
	if c.Total() != 17550 {
		t.Fatalf("Total = %d", c.Total())
	}
}

func TestPatientControlNumber(t *testing.T) {
	if got := PatientControlNumber("5e000000-0000-4000-8000-0000000000a1"); got != "5e000000000040008000" {
		t.Errorf("PatientControlNumber = %q", got)
	}
	if PatientControlNumber("SYNTH") != "" || PatientControlNumber("5E000000-0000-4000-8000-0000000000A1") != "" {
		t.Error("bad id gave a control number")
	}
}
