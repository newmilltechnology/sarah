package claims

import "time"

// Payer is an insurance payer a clinic bills. Name is how the clinic knows it;
// PayerID is its electronic payer id, the value of NM109 on the 837's payer
// loop. A payer is tenant configuration, not PHI.
type Payer struct {
	ID        string // uuid
	TenantID  string // uuid
	Name      string
	PayerID   string
	Synthetic bool
}

// Priority is a coverage's order of responsibility.
type Priority string

// The coverage priorities this module accepts.
const (
	PriorityPrimary   Priority = "primary"
	PrioritySecondary Priority = "secondary"
)

// Coverage is one client's insurance coverage with one payer.
//
// EffectiveFrom and EffectiveTo are calendar dates (UTC midnight).
// EffectiveTo is nil for open-ended coverage, and the coverage is active on
// it, inclusive.
type Coverage struct {
	ID            string // uuid
	TenantID      string // uuid
	ClientRef     string // uuid of the client record
	PayerRef      string // uuid of the Payer
	MemberID      string
	Relationship  Relationship
	Priority      Priority
	EffectiveFrom time.Time  // date only
	EffectiveTo   *time.Time // date only, nil when open-ended
	// Subscriber is the policy holder when the client is not: required when
	// Relationship is not self, and nil when it is.
	Subscriber *Subscriber
	Synthetic  bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// The sex values a subscriber may carry, as the 837's DMG03 writes them.
const (
	SexMale    = "M"
	SexFemale  = "F"
	SexUnknown = "U"
)

// Address is a US street address. State is a two-letter USPS code; Zip is
// five or nine digits, with no hyphen.
type Address struct {
	Line1, Line2, City, State, Zip string
}

// Subscriber is the insurance policy holder when that person is not the
// client (a parent, a spouse). The Client Record module does not hold this
// person; the coverage does. Every field is P1.
type Subscriber struct {
	Family, Given, Middle string
	Suffix                string    // optional, such as "JR"
	DateOfBirth           time.Time // date only; zero when not given
	Sex                   string    // SexMale, SexFemale or SexUnknown
	Address               Address
}

// ActiveOn reports whether the coverage is in effect on the calendar day of
// at, taken in UTC.
func (c Coverage) ActiveOn(at time.Time) bool {
	day := DateOf(at)
	if day.Before(DateOf(c.EffectiveFrom)) {
		return false
	}
	if c.EffectiveTo != nil && day.After(DateOf(*c.EffectiveTo)) {
		return false
	}
	return true
}

// DateOf returns the UTC calendar day of t, at midnight UTC.
func DateOf(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
