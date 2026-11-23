// Package x837 writes professional claims as an ASC X12 837P interchange,
// version 005010X222A1, with the Go standard library only.
//
// Output is deterministic: control numbers, the date and time, and every
// party's details are injected by the caller, so the same input always gives
// the same bytes. Each claim goes in its own transaction set (ST/SE) within
// one functional group (GS/GE) and one interchange (ISA/IEA).
//
// CONFORMANCE IS UNVERIFIED. The segment layout follows the published
// structure of the 005010X222A1 implementation guide as far as this module
// uses it (loops 1000A/B, 2000A/2010AA, 2000B/2010BA/2010BB, 2000C/2010CA,
// 2300, 2310B, 2400), but it has not been checked against the full guide.
// Until a clearinghouse's validator has accepted output from this package,
// treat it as a draft of the format, not as a conforming 837P.
//
// Names, addresses and dates of birth are P1 PHI. They are taken from the
// caller for one call and never stored or logged here; errors carry an x12
// code and a segment position only.
package x837

import (
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/x12"
)

// Version is GS08 and ST03 of an 837P.
const Version = "005010X222A1"

// Address is a street address.
type Address struct {
	Line1, Line2, City, State, Zip string
}

// Person is a subscriber or patient as the 837 names them.
type Person struct {
	Last, First, Middle string
	Suffix              string    // NM107, such as "JR"; empty for none
	DateOfBirth         time.Time // date only
	Sex                 string    // "M", "F" or "U"
	Address             Address
}

// SubscriberPerson returns a coverage's subscriber block as the 837's
// subscriber (loop 2010BA), for a claim whose patient is not the subscriber.
func SubscriberPerson(s claims.Subscriber) Person {
	a := s.Address
	return Person{Last: s.Family, First: s.Given, Middle: s.Middle, Suffix: s.Suffix,
		DateOfBirth: s.DateOfBirth, Sex: s.Sex,
		Address: Address{Line1: a.Line1, Line2: a.Line2, City: a.City, State: a.State, Zip: a.Zip}}
}

// Name is a provider's personal name.
type Name struct {
	Last, First string
}

// Submitter is loop 1000A: who sends the file.
type Submitter struct {
	Name, ID, ContactName, Phone string
}

// Receiver is loop 1000B: who receives the file.
type Receiver struct {
	Name, ID string
}

// BillingProvider is loop 2010AA: the clinic. TaxID is its EIN, nine digits.
type BillingProvider struct {
	OrgName string
	TaxID   string
	Address Address
}

// Payer is loop 2010BB. FilingCode is SBR09, such as "CI" commercial; empty
// means "CI".
type Payer struct {
	Name       string
	FilingCode string
}

// Item is one claim with the parties it needs. Patient is nil when the
// subscriber is the patient (claim relationship self) and must be set
// otherwise.
type Item struct {
	Claim         claims.Claim
	Billing       BillingProvider
	RenderingName Name
	Subscriber    Person
	Patient       *Person
	Payer         Payer
}

// Batch is a whole interchange: the envelope, the submitter and receiver, and
// the claims, one transaction set each. FirstSetControl numbers the first ST;
// each later set takes the next number.
type Batch struct {
	Envelope        x12.Envelope
	Submitter       Submitter
	Receiver        Receiver
	FirstSetControl int
	Items           []Item
}

// Generate writes the batch as an 837P interchange. Envelope.FunctionalID and
// Envelope.Version are set here ("HC", Version). Each claim must pass
// claims.Claim.Validate. Errors are x12 *Error values or claims validation
// errors, neither of which carries content.
func Generate(b Batch) ([]byte, error) {
	if len(b.Items) == 0 || b.FirstSetControl < 1 {
		return nil, x12.Errf(x12.CodeEnvelope, 0)
	}
	env := b.Envelope
	env.FunctionalID = "HC"
	env.Version = Version
	w, err := x12.NewWriter(env)
	if err != nil {
		return nil, err
	}
	at := env.At.UTC()
	for n, it := range b.Items {
		if err := it.Claim.Validate(); err != nil {
			return nil, err
		}
		if (it.Claim.Relationship == claims.RelationshipSelf) != (it.Patient == nil) {
			return nil, x12.Errf(x12.CodeSyntax, 0)
		}
		w.Begin("837", b.FirstSetControl+n)
		writeClaim(w, b, it, at)
		w.End()
	}
	return w.Finish()
}

func writeClaim(w *x12.Writer, b Batch, it Item, at time.Time) {
	c := it.Claim
	// Header.
	w.Seg("BHT", "0019", "00", w.SetControl(), at.Format("20060102"), at.Format("1504"), "CH")
	// 1000A submitter, 1000B receiver.
	w.Seg("NM1", "41", "2", b.Submitter.Name, "", "", "", "", "46", b.Submitter.ID)
	w.Seg("PER", "IC", b.Submitter.ContactName, "TE", b.Submitter.Phone)
	w.Seg("NM1", "40", "2", b.Receiver.Name, "", "", "", "", "46", b.Receiver.ID)

	// 2000A billing provider level, 2010AA billing provider.
	w.Seg("HL", "1", "", "20", "1")
	w.Seg("PRV", "BI", "PXC", c.Billing.Taxonomy)
	w.Seg("NM1", "85", "2", it.Billing.OrgName, "", "", "", "", "XX", c.Billing.NPI)
	address(w, it.Billing.Address)
	w.Seg("REF", "EI", it.Billing.TaxID)

	// 2000B subscriber level.
	self := c.Relationship == claims.RelationshipSelf
	child := "1"
	sbr02 := ""
	if self {
		child = "0"
		sbr02 = "18"
	}
	filing := it.Payer.FilingCode
	if filing == "" {
		filing = "CI"
	}
	w.Seg("HL", "2", "1", "22", child)
	w.Seg("SBR", "P", sbr02, "", "", "", "", "", "", filing)
	// 2010BA subscriber.
	s := it.Subscriber
	w.Seg("NM1", "IL", "1", s.Last, s.First, s.Middle, "", s.Suffix, "MI", c.MemberID)
	address(w, s.Address)
	if !s.DateOfBirth.IsZero() {
		w.Seg("DMG", "D8", s.DateOfBirth.Format("20060102"), s.Sex)
	}
	// 2010BB payer.
	w.Seg("NM1", "PR", "2", it.Payer.Name, "", "", "", "", "PI", c.PayerID)

	// 2000C patient level, when the patient is not the subscriber.
	if !self {
		rel, _ := c.Relationship.X12Code()
		p := it.Patient
		w.Seg("HL", "3", "2", "23", "0")
		w.Seg("PAT", rel)
		w.Seg("NM1", "QC", "1", p.Last, p.First, p.Middle, "", p.Suffix)
		address(w, p.Address)
		w.Seg("DMG", "D8", p.DateOfBirth.Format("20060102"), p.Sex)
	}

	// 2300 claim.
	freq, _ := c.Frequency.X12Code()
	pos := c.Lines[0].PlaceOfService
	w.Seg("CLM", claims.PatientControlNumber(c.ID), x12.FormatCents(c.TotalCents), "", "",
		w.Comp(pos, "B", freq), "Y", "A", "Y", "Y")
	if c.Frequency != claims.FrequencyOriginal {
		w.Seg("REF", "F8", c.OriginalRef)
	}
	hi := make([]string, len(c.Diagnoses))
	for i, d := range c.Diagnoses {
		q := "ABF"
		if i == 0 {
			q = "ABK"
		}
		hi[i] = w.Comp(q, claims.NormalizeICD10(d))
	}
	w.Seg("HI", hi...)

	// 2310B rendering provider.
	w.Seg("NM1", "82", "1", it.RenderingName.Last, it.RenderingName.First, "", "", "", "XX", c.Rendering.NPI)
	w.Seg("PRV", "PE", "PXC", c.Rendering.Taxonomy)

	// 2400 service lines.
	for i, l := range c.Lines {
		w.Seg("LX", strconv.Itoa(i+1))
		proc := append([]string{"HC", l.Code}, l.Modifiers...)
		ptr := make([]string, len(l.DiagPointers))
		for j, p := range l.DiagPointers {
			ptr[j] = strconv.Itoa(p)
		}
		linePOS := ""
		if l.PlaceOfService != pos {
			linePOS = l.PlaceOfService
		}
		w.Seg("SV1", w.Comp(proc...), x12.FormatCents(l.ChargeCents), "UN", strconv.Itoa(l.Units),
			linePOS, "", w.Comp(ptr...))
		w.Seg("DTP", "472", "D8", l.ServiceDate.Format("20060102"))
	}
}

func address(w *x12.Writer, a Address) {
	if a.Line1 == "" {
		return
	}
	w.Seg("N3", a.Line1, a.Line2)
	w.Seg("N4", a.City, a.State, strings.ReplaceAll(a.Zip, "-", ""))
}
