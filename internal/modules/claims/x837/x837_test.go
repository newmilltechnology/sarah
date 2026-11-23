package x837

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/x12"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func envelope() x12.Envelope {
	return x12.Envelope{
		Separators:         x12.DefaultSeparators,
		SenderQualifier:    "ZZ",
		SenderID:           "SYNTHCLINIC",
		ReceiverQualifier:  "ZZ",
		ReceiverID:         "SYNTHCH",
		AppSenderCode:      "SYNTHCLINIC",
		AppReceiverCode:    "SYNTHCH",
		InterchangeControl: 101,
		GroupControl:       11,
		At:                 time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC),
		LineBreak:          true,
	}
}

func selfItem() Item {
	return Item{
		Claim: claimfixtures.Claim(),
		Billing: BillingProvider{
			OrgName: "SYNTH COUNSELING LLC",
			TaxID:   "000000001",
			Address: Address{Line1: "1 SYNTH WAY", City: "SYNTHVILLE", State: "MN", Zip: "55401-0000"},
		},
		RenderingName: Name{Last: "SYNTHCLINICIAN", First: "ALEX"},
		Subscriber: Person{
			Last: "SYNTHCLIENT", First: "JORDAN", DateOfBirth: claimfixtures.Date(1990, 4, 5), Sex: "U",
			Address: Address{Line1: "2 SYNTH ST", City: "SYNTHVILLE", State: "MN", Zip: "55401"},
		},
		Payer: Payer{Name: claimfixtures.PayerName},
	}
}

func dependentItem() Item {
	it := selfItem()
	it.Claim.Relationship = claims.RelationshipChild
	it.Claim.Frequency = claims.FrequencyReplacement
	it.Claim.OriginalRef = "SYNTHPCN0001"
	it.Claim.Lines[1].PlaceOfService = "11"
	it.Subscriber = SubscriberPerson(claimfixtures.Subscriber())
	it.Patient = &Person{Last: "SYNTHCLIENT", First: "SAM", DateOfBirth: claimfixtures.Date(2014, 2, 3), Sex: "F",
		Address: Address{Line1: "2 SYNTH ST", City: "SYNTHVILLE", State: "MN", Zip: "55401"}}
	it.Payer.FilingCode = "MC"
	return it
}

func batch(items ...Item) Batch {
	return Batch{
		Envelope:        envelope(),
		Submitter:       Submitter{Name: "SYNTH COUNSELING LLC", ID: "SYNTHCLINIC", ContactName: "SYNTH BILLING", Phone: "5555550100"},
		Receiver:        Receiver{Name: "SYNTH CLEARINGHOUSE", ID: "SYNTHCH"},
		FirstSetControl: 1,
		Items:           items,
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run go test -update once)", name, err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden:\n got:\n%s\nwant:\n%s", name, got, want)
	}
}

func TestGoldenSelf(t *testing.T) {
	out, err := Generate(batch(selfItem()))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "self.golden", out)
}

func TestGoldenDependentReplacementTwoSets(t *testing.T) {
	b := batch(selfItem(), dependentItem())
	b.FirstSetControl = 41
	out, err := Generate(b)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "dependent_two_sets.golden", out)
}

func TestDeterministicAndEnvelopeChecks(t *testing.T) {
	a, err := Generate(batch(selfItem(), dependentItem()))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(batch(selfItem(), dependentItem()))
	if !bytes.Equal(a, b) {
		t.Fatal("output is not deterministic")
	}
	ic, err := x12.Parse(a)
	if err != nil {
		t.Fatalf("own output fails the envelope check: %v", err)
	}
	g := ic.Groups[0]
	if g.FunctionalID() != "HC" || g.Version() != Version || len(g.Sets) != 2 {
		t.Fatal("group header wrong")
	}
	for _, s := range g.Sets {
		if s.ID() != "837" || s.ST.El(3) != Version {
			t.Fatal("ST wrong")
		}
	}
}

func TestCustomSeparators(t *testing.T) {
	b := batch(dependentItem())
	b.Envelope.Separators = x12.Separators{Element: '|', Component: '>', Repetition: '!', Segment: '~'}
	out, err := Generate(b)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "SV1|HC>90837>95|150|UN|1|||1>2~") || !strings.Contains(s, "CLM|5e000000000040008000|175.5|||10>B>7|Y|A|Y|Y~") {
		t.Fatalf("custom separators not applied:\n%s", s)
	}
	if _, err := x12.Parse(out); err != nil {
		t.Fatal(err)
	}
}

func TestRefusals(t *testing.T) {
	it := selfItem()
	it.Subscriber.Last = "SYNTH*CLIENT"
	if _, err := Generate(batch(it)); x12.CodeOf(err) != x12.CodeContent {
		t.Errorf("separator in a name: %v", err)
	} else if strings.Contains(err.Error(), "SYNTH") {
		t.Error("error carries content")
	}
	it = selfItem()
	it.Claim.TotalCents++
	if _, err := Generate(batch(it)); err == nil {
		t.Error("invalid claim generated")
	}
	it = dependentItem()
	it.Patient = nil
	if _, err := Generate(batch(it)); err == nil {
		t.Error("dependent without patient generated")
	}
	it = selfItem()
	it.Patient = &Person{Last: "SYNTH"}
	if _, err := Generate(batch(it)); err == nil {
		t.Error("self with patient generated")
	}
	if _, err := Generate(batch()); err == nil {
		t.Error("empty batch generated")
	}
}

// NM107 carries the suffix when it is set, on the subscriber and on the
// patient, and is left off when it is not.
func TestSuffixNM107(t *testing.T) {
	it := dependentItem()
	it.Patient.Suffix = "III"
	out, err := Generate(batch(it))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"NM1*IL*1*SYNTHPARENT*RILEY*Q**JR*MI*SYNTHM0001~", "NM1*QC*1*SYNTHCLIENT*SAM***III~"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in:\n%s", want, s)
		}
	}
	it.Subscriber.Suffix, it.Patient.Suffix = "", ""
	out, _ = Generate(batch(it))
	s = string(out)
	for _, want := range []string{"NM1*IL*1*SYNTHPARENT*RILEY*Q***MI*SYNTHM0001~", "NM1*QC*1*SYNTHCLIENT*SAM~"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in:\n%s", want, s)
		}
	}
}

// SubscriberPerson carries every part of the coverage's block.
func TestSubscriberPerson(t *testing.T) {
	s := claimfixtures.Subscriber()
	p := SubscriberPerson(s)
	want := Person{Last: s.Family, First: s.Given, Middle: s.Middle, Suffix: s.Suffix, DateOfBirth: s.DateOfBirth,
		Sex: s.Sex, Address: Address{Line1: s.Address.Line1, Line2: s.Address.Line2, City: s.Address.City,
			State: s.Address.State, Zip: s.Address.Zip}}
	if p != want {
		t.Fatalf("SubscriberPerson = %+v", p)
	}
}
