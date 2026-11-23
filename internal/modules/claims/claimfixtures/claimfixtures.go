// Package claimfixtures builds synthetic claims, payers and coverage for
// tests. Every value is fake: names start with "SYNTH", NPIs are made from
// fixed nine-digit stems with a computed check digit, ids are fixed uuids so
// golden files stay stable, and every record carries Synthetic true.
package claimfixtures

import (
	"time"

	"newmill-platform/internal/modules/claims"
)

// Fixed ids for the fixtures.
const (
	TenantID    = "5e000000-0000-4000-8000-000000000001"
	OtherTenant = "5e000000-0000-4000-8000-000000000002"
	ClientID    = "5e000000-0000-4000-8000-0000000000c1"
	ClaimID     = "5e000000-0000-4000-8000-0000000000a1"
	PayerRef    = "5e000000-0000-4000-8000-0000000000b1"
	CoverageID  = "5e000000-0000-4000-8000-0000000000d1"
	Clinician   = "5e000000-0000-4000-8000-0000000000e1"

	PayerName = "SYNTH HEALTH PLAN"
	PayerID   = "SYNTH01"
	MemberID  = "SYNTHM0001"
)

// NPI returns a synthetic NPI built from a nine-digit stem and its check
// digit. It panics on a bad stem, which is a test bug.
func NPI(stem string) string {
	d, ok := claims.NPICheckDigit(stem)
	if !ok {
		panic("claimfixtures: NPI stem must be nine digits")
	}
	return stem + string(d)
}

// RenderingNPI and BillingNPI are the fixtures' two providers.
var (
	RenderingNPI = NPI("199999990")
	BillingNPI   = NPI("299999990")
)

// Date returns the UTC midnight of a calendar day.
func Date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Claim returns a valid synthetic draft claim with two lines and two
// diagnoses: a 53-minute psychotherapy session by telehealth and an
// interactive complexity add-on.
func Claim() claims.Claim {
	c := claims.Claim{
		ID:           ClaimID,
		TenantID:     TenantID,
		ClientRef:    ClientID,
		Rendering:    claims.Provider{NPI: RenderingNPI, Taxonomy: "101YM0800X", UserRef: Clinician},
		Billing:      claims.Provider{NPI: BillingNPI, Taxonomy: "261QM0801X"},
		PayerRef:     PayerRef,
		PayerID:      PayerID,
		MemberID:     MemberID,
		Relationship: claims.RelationshipSelf,
		Diagnoses:    []string{"F41.1", "F33.1"},
		Lines: []claims.ServiceLine{
			{ServiceDate: Date(2026, 11, 2), Code: "90837", Modifiers: []string{"95"}, Units: 1,
				ChargeCents: 15000, PlaceOfService: "10", DiagPointers: []int{1, 2}},
			{ServiceDate: Date(2026, 11, 2), Code: "90785", Units: 1,
				ChargeCents: 2550, PlaceOfService: "10", DiagPointers: []int{1}},
		},
		Frequency: claims.FrequencyOriginal,
		Status:    claims.StatusDraft,
		Synthetic: true,
		CreatedAt: time.Date(2026, 11, 3, 15, 4, 5, 0, time.UTC),
		UpdatedAt: time.Date(2026, 11, 3, 15, 4, 5, 0, time.UTC),
	}
	c.TotalCents = c.Total()
	return c
}

// Payer returns the fixtures' synthetic payer.
func Payer() claims.Payer {
	return claims.Payer{ID: PayerRef, TenantID: TenantID, Name: PayerName, PayerID: PayerID, Synthetic: true}
}

// Coverage returns the fixtures' synthetic primary coverage, active from
// 2026-01-01 with no end.
func Coverage() claims.Coverage {
	return claims.Coverage{
		ID: CoverageID, TenantID: TenantID, ClientRef: ClientID, PayerRef: PayerRef,
		MemberID: MemberID, Relationship: claims.RelationshipSelf, Priority: claims.PriorityPrimary,
		EffectiveFrom: Date(2026, 1, 1), Synthetic: true,
	}
}

// DependentCoverageID is the id of DependentCoverage.
const DependentCoverageID = "5e000000-0000-4000-8000-0000000000d2"

// Subscriber returns the fixtures' synthetic policy holder: a parent of the
// client, with every optional field set.
func Subscriber() claims.Subscriber {
	return claims.Subscriber{
		Family: "SYNTHPARENT", Given: "RILEY", Middle: "Q", Suffix: "JR",
		DateOfBirth: Date(1984, 7, 9), Sex: claims.SexFemale,
		Address: claims.Address{Line1: "2 SYNTH ST", Line2: "UNIT 3", City: "SYNTHVILLE", State: "MN", Zip: "55401"},
	}
}

// DependentCoverage returns a coverage on which the client is the
// subscriber's child, with Subscriber set, active from 2026-01-01 with no
// end. Its member id is the fixtures' MemberID.
func DependentCoverage() claims.Coverage {
	c := Coverage()
	c.ID = DependentCoverageID
	c.Relationship = claims.RelationshipChild
	s := Subscriber()
	c.Subscriber = &s
	return c
}
