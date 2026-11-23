package forms

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

func goodDef() Definition {
	return Definition{
		Fields: []Field{
			{Key: "intro", Label: "About this form", Kind: KindInfo, Text: "SYNTH Please answer every question.\nThank you."},
			{Key: "full_name", Label: " Full name ", Kind: KindText, Required: true},
			{Key: "notes", Label: "Notes", Kind: KindLongText},
			{Key: "start_date", Label: "Start date", Kind: KindDate},
			{Key: "colour", Label: "Colour", Kind: KindChoice, Options: []string{" Red", "Blue "}, Class: phiguard.P2},
			{Key: "agree", Label: "Agree?", Kind: KindYesNo, Required: true},
		},
		Signature: SignatureOneSigner,
		Statement: " SYNTH I have read this form. ",
	}
}

func TestCheckDefinitionCleans(t *testing.T) {
	d, err := CheckDefinition(goodDef())
	if err != nil {
		t.Fatalf("CheckDefinition: %v", err)
	}
	if d.Fields[1].Label != "Full name" || d.Fields[4].Options[0] != "Red" || d.Fields[4].Options[1] != "Blue" {
		t.Fatal("text not trimmed")
	}
	if d.Fields[1].Class != phiguard.P1 || d.Fields[4].Class != phiguard.P2 || d.Fields[0].Class != phiguard.P0 {
		t.Fatal("classes not set")
	}
	if d.Statement != "SYNTH I have read this form." {
		t.Fatal("statement not trimmed")
	}
	if d.Class() != phiguard.P2 {
		t.Fatalf("Class = %v", d.Class())
	}
	again, err := CheckDefinition(d)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := d.SHA256()
	b, _ := again.SHA256()
	if a != b || len(a) != 64 {
		t.Fatal("checking twice changes the hash")
	}
}

func TestCheckDefinitionRefuses(t *testing.T) {
	cases := map[string]func(d *Definition){
		"no fields":            func(d *Definition) { d.Fields = nil },
		"only info":            func(d *Definition) { d.Fields = d.Fields[:1] },
		"bad key":              func(d *Definition) { d.Fields[1].Key = "Full Name" },
		"duplicate key":        func(d *Definition) { d.Fields[2].Key = "full_name" },
		"empty label":          func(d *Definition) { d.Fields[1].Label = "  " },
		"control in label":     func(d *Definition) { d.Fields[1].Label = "a\nb" },
		"unknown kind":         func(d *Definition) { d.Fields[1].Kind = "signature" },
		"options on text":      func(d *Definition) { d.Fields[1].Options = []string{"x"} },
		"choice no options":    func(d *Definition) { d.Fields[4].Options = nil },
		"duplicate option":     func(d *Definition) { d.Fields[4].Options = []string{"a", " a"} },
		"bad class":            func(d *Definition) { d.Fields[1].Class = 9 },
		"info required":        func(d *Definition) { d.Fields[0].Required = true },
		"info with class":      func(d *Definition) { d.Fields[0].Class = phiguard.P2 },
		"info empty":           func(d *Definition) { d.Fields[0].Text = "" },
		"text on answer field": func(d *Definition) { d.Fields[1].Text = "x" },
		"bad signature":        func(d *Definition) { d.Signature = "two" },
		"no statement":         func(d *Definition) { d.Statement = "" },
		"statement unsigned":   func(d *Definition) { d.Signature = SignatureNone },
		"long statement":       func(d *Definition) { d.Statement = strings.Repeat("x", MaxStatementRunes+1) },
		"too many fields": func(d *Definition) {
			for i := 0; i <= MaxFields; i++ {
				d.Fields = append(d.Fields, Field{Key: fmt.Sprintf("f%d", i), Label: "x", Kind: KindText})
			}
		},
	}
	for name, mut := range cases {
		d := goodDef()
		mut(&d)
		if _, err := CheckDefinition(d); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCheckDefinitionDoesNotShareSlices(t *testing.T) {
	in := goodDef()
	out, err := CheckDefinition(in)
	if err != nil {
		t.Fatal(err)
	}
	out.Fields[1].Label = "changed"
	out.Fields[4].Options[0] = "changed"
	if in.Fields[1].Label == "changed" || in.Fields[4].Options[0] == "changed" {
		t.Fatal("result shares the caller's slices")
	}
}

func TestValidate(t *testing.T) {
	d, _ := CheckDefinition(goodDef())
	got, err := d.Validate(Answers{"full_name": " SYNTH Avery ", "agree": "yes", "colour": "Red", "notes": "a\nb", "start_date": ""})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got["full_name"] != "SYNTH Avery" || len(got) != 4 {
		t.Fatalf("cleaned answers wrong: %d", len(got))
	}
	cases := []struct {
		ans     Answers
		key     string
		problem string
	}{
		{Answers{"agree": "yes"}, "full_name", ProblemRequired},
		{Answers{"full_name": "x", "agree": "maybe"}, "agree", ProblemBadYesNo},
		{Answers{"full_name": "x", "agree": "no", "colour": "Green"}, "colour", ProblemBadChoice},
		{Answers{"full_name": "x", "agree": "no", "start_date": "2026-02-30"}, "start_date", ProblemBadDate},
		{Answers{"full_name": "x\ty", "agree": "no"}, "full_name", ProblemBadText},
		{Answers{"full_name": strings.Repeat("x", MaxTextRunes+1), "agree": "no"}, "full_name", ProblemTooLong},
		{Answers{"full_name": "x", "agree": "no", "nope": "1"}, "nope", ProblemUnknownKey},
		{Answers{"full_name": "x", "agree": "no", "intro": "1"}, "intro", ProblemUnknownKey},
		{Answers{"full_name": "x", "agree": "no", "SECRET VALUE": "1"}, "?", ProblemUnknownKey},
	}
	for _, c := range cases {
		_, err := d.Validate(c.ans)
		var ae *AnswerError
		if !errors.As(err, &ae) || ae.Key != c.key || ae.Problem != c.problem || !errors.Is(err, ErrInvalid) {
			t.Errorf("answers %v: err = %v", c.key, err)
		}
	}
	if _, err := d.ValidateDraft(Answers{"notes": "SYNTH part way"}); err != nil {
		t.Fatalf("ValidateDraft allows missing required answers: %v", err)
	}
	if _, err := d.ValidateDraft(Answers{"agree": "perhaps"}); err == nil {
		t.Fatal("ValidateDraft still checks the answers it is given")
	}
}

func TestDefinitionHashChanges(t *testing.T) {
	d, _ := CheckDefinition(goodDef())
	a, _ := d.SHA256()
	d2, _ := CheckDefinition(goodDef())
	d2.Fields[1].Required = false
	b, _ := d2.SHA256()
	if a == b {
		t.Fatal("hash ignores a change")
	}
}

func TestCheckMark(t *testing.T) {
	m, err := CheckMark(Mark{Kind: MarkTyped, TypedName: " SYNTH Avery Quill "})
	if err != nil || m.TypedName != "SYNTH Avery Quill" {
		t.Fatalf("typed: %v", err)
	}
	if _, err := CheckMark(Mark{Kind: MarkDrawn, Strokes: [][]Point{{{0, 0}, {1000, 1000}}, {{5, 5}}}}); err != nil {
		t.Fatalf("drawn: %v", err)
	}
	bad := []Mark{
		{Kind: MarkTyped},
		{Kind: MarkTyped, TypedName: "a\nb"},
		{Kind: MarkTyped, TypedName: strings.Repeat("x", MaxTypedNameRunes+1)},
		{Kind: MarkTyped, TypedName: "x", Strokes: [][]Point{{{1, 1}}}},
		{Kind: MarkDrawn},
		{Kind: MarkDrawn, Strokes: [][]Point{{}}},
		{Kind: MarkDrawn, Strokes: [][]Point{{{1001, 0}}}},
		{Kind: MarkDrawn, Strokes: [][]Point{{{0, -1}}}},
		{Kind: MarkDrawn, TypedName: "x", Strokes: [][]Point{{{1, 1}}}},
		{Kind: "stamp", TypedName: "x"},
	}
	for i, m := range bad {
		if _, err := CheckMark(m); !errors.Is(err, ErrInvalid) {
			t.Errorf("bad mark %d accepted", i)
		}
	}
	many := make([][]Point, MaxStrokes)
	for i := range many {
		many[i] = make([]Point, MaxStrokePoints)
	}
	if _, err := CheckMark(Mark{Kind: MarkDrawn, Strokes: many}); !errors.Is(err, ErrInvalid) {
		t.Fatal("too many points in total accepted")
	}
}

func signed() Signed {
	return Signed{TenantID: "t", ResponseID: "r", VersionID: "v", DefinitionSHA256: "d", Answers: Answers{"a": "1"},
		Statement: "s", ConsentText: "c", Mark: Mark{Kind: MarkTyped, TypedName: "SYNTH n"}, SignerKind: SignerStaff,
		SignerUserID: "u", IdentityCheck: IdentityStaffSession, SignedAt: time.Date(2026, 11, 23, 1, 2, 3, 456000, time.UTC)}
}

func TestDocumentSHA256CoversEveryField(t *testing.T) {
	base, err := DocumentSHA256(signed())
	if err != nil || len(base) != 64 {
		t.Fatalf("DocumentSHA256: %v", err)
	}
	if again, _ := DocumentSHA256(signed()); again != base {
		t.Fatal("not deterministic")
	}
	muts := []func(s *Signed){
		func(s *Signed) { s.TenantID = "t2" },
		func(s *Signed) { s.ResponseID = "r2" },
		func(s *Signed) { s.VersionID = "v2" },
		func(s *Signed) { s.DefinitionSHA256 = "d2" },
		func(s *Signed) { s.Answers = Answers{"a": "2"} },
		func(s *Signed) { s.Statement = "s2" },
		func(s *Signed) { s.ConsentText = "c2" },
		func(s *Signed) { s.Mark.TypedName = "SYNTH m" },
		func(s *Signed) { s.SignerKind = SignerInPerson },
		func(s *Signed) { s.SignerUserID = "u2" },
		func(s *Signed) { s.IdentityCheck = "x" },
		func(s *Signed) { s.SignedAt = s.SignedAt.Add(time.Microsecond) },
		func(s *Signed) { s.PortalLinkID = "l2" },
		// The length prefixes keep a byte moving between fields from
		// giving the same hash.
		func(s *Signed) { s.TenantID, s.ResponseID = "tr", "" },
	}
	for i, m := range muts {
		s := signed()
		m(&s)
		if h, _ := DocumentSHA256(s); h == base {
			t.Errorf("change %d does not change the hash", i)
		}
	}
}

func TestRoundTrips(t *testing.T) {
	a := Answers{"b": "2", "a": "1"}
	b, _ := a.Canonical()
	if string(b) != `{"a":"1","b":"2"}` {
		t.Fatalf("canonical answers %s", b)
	}
	back, err := ParseAnswers(b)
	if err != nil || back["a"] != "1" || len(back) != 2 {
		t.Fatal("ParseAnswers")
	}
	if _, err := ParseAnswers([]byte(`{"a":"1"} {}`)); err == nil {
		t.Fatal("trailing data accepted")
	}
	m := Mark{Kind: MarkDrawn, Strokes: [][]Point{{{1, 2}, {3, 4}}}}
	mb, _ := m.Canonical()
	mm, err := ParseMark(mb)
	if err != nil || mm.Strokes[0][1] != (Point{3, 4}) {
		t.Fatal("ParseMark")
	}
	d, _ := CheckDefinition(goodDef())
	db, _ := d.Canonical()
	dd, err := ParseDefinition(db)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := d.SHA256()
	y, _ := dd.SHA256()
	if x != y {
		t.Fatal("definition round trip changes the hash")
	}
	if _, err := ParseDefinition([]byte(`{"fields":[],"signature":"none","extra":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestNoContentInStrings(t *testing.T) {
	secret := "SYNTH-SECRET-VALUE"
	vals := []any{
		Answers{"k": secret},
		Mark{Kind: MarkTyped, TypedName: secret},
		Response{ID: "id", OwnerID: secret},
		&AnswerError{Key: "k", Problem: ProblemBadText},
	}
	for _, v := range vals {
		for _, s := range []string{fmt.Sprint(v), fmt.Sprintf("%v %+v %#v", v, v, v)} {
			if strings.Contains(s, secret) {
				t.Errorf("%T prints its content", v)
			}
		}
		var b strings.Builder
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "v", v)
		if strings.Contains(b.String(), secret) {
			t.Errorf("%T logs its content", v)
		}
	}
}

func TestSettingsAndOwners(t *testing.T) {
	r := settings.NewRegistry()
	if err := r.Register(Settings()...); err != nil {
		t.Fatalf("settings do not register: %v", err)
	}
	for _, d := range Settings() {
		if d.Module() != "forms" || strings.Contains(strings.ToLower(d.Label+d.Help), "esign act") {
			t.Errorf("setting %s", d.Key)
		}
	}
	if !KindAllowed(KindsTypedOrDrawn, MarkDrawn) || KindAllowed(KindsTyped, MarkDrawn) || KindAllowed("x", MarkTyped) {
		t.Fatal("KindAllowed")
	}
	for _, ok := range [][2]string{{"customer", "abc-1"}, {"property.unit", "A_1"}} {
		if !ValidOwner(ok[0], ok[1]) {
			t.Errorf("owner %v refused", ok)
		}
	}
	for _, bad := range [][2]string{{"Customer", "a"}, {"a.b.c", "a"}, {"customer", ""}, {"customer", "a b"}, {"customer", strings.Repeat("a", 129)}} {
		if ValidOwner(bad[0], bad[1]) {
			t.Errorf("owner %v accepted", bad)
		}
	}
	if !ValidVoidReason(VoidWithdrawn) || ValidVoidReason("because") {
		t.Fatal("ValidVoidReason")
	}
}
