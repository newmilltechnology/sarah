package claims

import (
	"errors"
	"fmt"
	"time"

	"newmill-platform/internal/ids"
)

// Limits the validation enforces.
const (
	// MaxLineChargeCents is the largest charge one line may carry: $99,999.99.
	MaxLineChargeCents = 9_999_999
	// MaxUnits is the most units one line may carry.
	MaxUnits = 999
	maxIDLen = 50
)

// ErrInvalid is the error every Validate failure in this package wraps; test
// for it with errors.Is. The message names the offending field and why, never
// its value, so it is safe to log and to show.
var ErrInvalid = errors.New("claims: invalid")

// fieldErr names the bad field and why. It never takes the value.
func fieldErr(field, why string) error {
	return fmt.Errorf("%w: field %s: %s", ErrInvalid, field, why)
}

func lineErr(i int, field, why string) error {
	return fmt.Errorf("%w: field lines[%d].%s: %s", ErrInvalid, i, field, why)
}

type namedID struct{ field, value string }

func checkUUIDs(list []namedID) error {
	for _, id := range list {
		if !ids.IsUUID(id.value) {
			return fieldErr(id.field, "must be a lower-case uuid")
		}
	}
	return nil
}

// isDate reports whether t is a UTC midnight with no time of day.
func isDate(t time.Time) bool {
	return !t.IsZero() && t.Location() == time.UTC && t.Equal(DateOf(t))
}

// Validate reports whether the claim is well formed, or an error naming the
// first bad field. The error never carries a value.
//
// It checks: ids are lower-case uuids (rendering.user_ref may be empty;
// billing.user_ref must be empty); both NPIs pass the Luhn check with the
// 80840 prefix and both taxonomies have the right shape; payer_id and
// member_id are safe identifiers; the relationship, frequency and status are
// known; original_ref is set for a replacement or void and empty for an
// original; one to twelve distinct ICD-10-CM codes; one to fifty lines, each
// with a UTC date, a CPT/HCPCS code, up to four modifiers, 1 to 999 units, a
// positive charge in cents of at most MaxLineChargeCents, a place of service
// code and one to four distinct diagnosis pointers in range; total_cents
// equals the sum of the lines; and Synthetic is true.
func (c Claim) Validate() error {
	if err := checkUUIDs([]namedID{
		{"id", c.ID}, {"tenant_id", c.TenantID}, {"client_ref", c.ClientRef}, {"payer_ref", c.PayerRef},
	}); err != nil {
		return err
	}
	if c.Rendering.UserRef != "" && !ids.IsUUID(c.Rendering.UserRef) {
		return fieldErr("rendering.user_ref", "must be empty or a lower-case uuid")
	}
	if c.Billing.UserRef != "" {
		return fieldErr("billing.user_ref", "must be empty")
	}
	for _, p := range []struct {
		name string
		p    Provider
	}{{"rendering", c.Rendering}, {"billing", c.Billing}} {
		if !ValidNPI(p.p.NPI) {
			return fieldErr(p.name+".npi", "must be a valid NPI")
		}
		if !ValidTaxonomy(p.p.Taxonomy) {
			return fieldErr(p.name+".taxonomy", "must be a taxonomy code")
		}
	}
	if !validID(c.PayerID, 80) {
		return fieldErr("payer_id", "must be letters, digits or hyphens")
	}
	if !validID(c.MemberID, 80) {
		return fieldErr("member_id", "must be letters, digits or hyphens")
	}
	if _, ok := c.Relationship.X12Code(); !ok {
		return fieldErr("relationship", "must be a known relationship")
	}
	if _, ok := c.Frequency.X12Code(); !ok {
		return fieldErr("frequency", "must be original, replacement or void")
	}
	if c.Frequency == FrequencyOriginal {
		if c.OriginalRef != "" {
			return fieldErr("original_ref", "must be empty on an original claim")
		}
	} else if !validID(c.OriginalRef, maxIDLen) {
		return fieldErr("original_ref", "must be the payer claim control number on a replacement or void")
	}
	if !c.Status.Valid() {
		return fieldErr("status", "must be a known status")
	}
	if n := len(c.Diagnoses); n < 1 || n > MaxDiagnoses {
		return fieldErr("diagnoses", "must hold 1 to 12 codes")
	}
	seen := make(map[string]bool, len(c.Diagnoses))
	for i, d := range c.Diagnoses {
		if !ValidICD10(d) {
			return fieldErr(fmt.Sprintf("diagnoses[%d]", i), "must be an ICD-10-CM code")
		}
		n := NormalizeICD10(d)
		if seen[n] {
			return fieldErr(fmt.Sprintf("diagnoses[%d]", i), "must not repeat a code")
		}
		seen[n] = true
	}
	if n := len(c.Lines); n < 1 || n > MaxLines {
		return fieldErr("lines", "must hold 1 to 50 lines")
	}
	var total int64
	for i, l := range c.Lines {
		if err := l.validate(i, len(c.Diagnoses)); err != nil {
			return err
		}
		total += l.ChargeCents
	}
	if c.TotalCents != total {
		return fieldErr("total_cents", "must equal the sum of the line charges")
	}
	if !c.Synthetic {
		return fieldErr("synthetic", "must be true in this version")
	}
	return nil
}

// validate checks one line; i is its index for the error, nDiag the number of
// diagnoses its pointers may reach.
func (l ServiceLine) validate(i, nDiag int) error {
	if !isDate(l.ServiceDate) {
		return lineErr(i, "service_date", "must be a UTC date")
	}
	if !ValidProcedure(l.Code) {
		return lineErr(i, "code", "must be a CPT or HCPCS code")
	}
	if len(l.Modifiers) > MaxModifiers {
		return lineErr(i, "modifiers", "must hold at most 4")
	}
	for _, m := range l.Modifiers {
		if !ValidModifier(m) {
			return lineErr(i, "modifiers", "must be two letters or digits each")
		}
	}
	if l.Units < 1 || l.Units > MaxUnits {
		return lineErr(i, "units", "must be 1 to 999")
	}
	if l.ChargeCents <= 0 || l.ChargeCents > MaxLineChargeCents {
		return lineErr(i, "charge_cents", "must be positive integer cents within the limit")
	}
	if !ValidPlaceOfService(l.PlaceOfService) {
		return lineErr(i, "place_of_service", "must be two digits")
	}
	if n := len(l.DiagPointers); n < 1 || n > MaxPointers {
		return lineErr(i, "diag_pointers", "must hold 1 to 4 pointers")
	}
	seen := make(map[int]bool, len(l.DiagPointers))
	for _, p := range l.DiagPointers {
		if p < 1 || p > nDiag {
			return lineErr(i, "diag_pointers", "must point at a diagnosis on the claim")
		}
		if seen[p] {
			return lineErr(i, "diag_pointers", "must not repeat")
		}
		seen[p] = true
	}
	return nil
}

// Validate reports whether the payer is well formed: uuids, a non-empty name
// of at most 60 characters, a safe payer id, and Synthetic true.
func (p Payer) Validate() error {
	if err := checkUUIDs([]namedID{{"id", p.ID}, {"tenant_id", p.TenantID}}); err != nil {
		return err
	}
	if p.Name == "" || len(p.Name) > 60 || !printableNoSeparators(p.Name) {
		return fieldErr("name", "must be 1 to 60 printable characters without * ~ : ^")
	}
	if !validID(p.PayerID, 80) {
		return fieldErr("payer_id", "must be letters, digits or hyphens")
	}
	if !p.Synthetic {
		return fieldErr("synthetic", "must be true in this version")
	}
	return nil
}

// Validate reports whether the coverage is well formed: uuids, a safe member
// id, a known relationship and priority, effective dates that are UTC dates
// with the end (when set) not before the start, and Synthetic true.
func (c Coverage) Validate() error {
	if err := checkUUIDs([]namedID{
		{"id", c.ID}, {"tenant_id", c.TenantID}, {"client_ref", c.ClientRef}, {"payer_ref", c.PayerRef},
	}); err != nil {
		return err
	}
	if !validID(c.MemberID, 80) {
		return fieldErr("member_id", "must be letters, digits or hyphens")
	}
	if _, ok := c.Relationship.X12Code(); !ok {
		return fieldErr("relationship", "must be a known relationship")
	}
	if c.Priority != PriorityPrimary && c.Priority != PrioritySecondary {
		return fieldErr("priority", "must be primary or secondary")
	}
	if !isDate(c.EffectiveFrom) {
		return fieldErr("effective_from", "must be a UTC date")
	}
	if c.EffectiveTo != nil {
		if !isDate(*c.EffectiveTo) {
			return fieldErr("effective_to", "must be a UTC date")
		}
		if c.EffectiveTo.Before(c.EffectiveFrom) {
			return fieldErr("effective_to", "must not be before effective_from")
		}
	}
	if c.Relationship == RelationshipSelf {
		if c.Subscriber != nil {
			return fieldErr("subscriber", "must be empty when the relationship is self")
		}
	} else {
		if c.Subscriber == nil {
			return fieldErr("subscriber", "must be set when the relationship is not self")
		}
		if err := c.Subscriber.Validate(); err != nil {
			return err
		}
	}
	if !c.Synthetic {
		return fieldErr("synthetic", "must be true in this version")
	}
	return nil
}

// usStates are the two-letter USPS codes a subscriber's address may carry:
// the states, DC, the territories and the military post codes.
var usStates = map[string]bool{}

func init() {
	for _, s := range USStates() {
		usStates[s] = true
	}
}

// USStates returns every code ValidState accepts, in alphabetical order. The
// coverage table's CHECK holds the same list. The caller gets a fresh slice.
func USStates() []string {
	return []string{"AA", "AE", "AK", "AL", "AP", "AR", "AS", "AZ", "CA", "CO", "CT", "DC", "DE", "FL", "FM",
		"GA", "GU", "HI", "IA", "ID", "IL", "IN", "KS", "KY", "LA", "MA", "MD", "ME", "MH", "MI", "MN", "MO",
		"MP", "MS", "MT", "NC", "ND", "NE", "NH", "NJ", "NM", "NV", "NY", "OH", "OK", "OR", "PA", "PR", "PW",
		"RI", "SC", "SD", "TN", "TX", "UT", "VA", "VI", "VT", "WA", "WI", "WV", "WY"}
}

// ValidState reports whether s is a two-letter US state or territory code,
// upper case.
func ValidState(s string) bool { return usStates[s] }

// ValidZip reports whether s is five or nine digits.
func ValidZip(s string) bool {
	if len(s) != 5 && len(s) != 9 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// text reports whether s is 1 to max printable characters without X12
// separators and without leading or trailing spaces. An optional field may
// also be empty.
func text(s string, max int, optional bool) bool {
	if s == "" {
		return optional
	}
	return len(s) <= max && s[0] != ' ' && s[len(s)-1] != ' ' && printableNoSeparators(s)
}

// Validate reports whether the subscriber is well formed: a family and a
// given name, an optional middle name and suffix, a date of birth that is a
// UTC date when given, a sex of M, F or U, and an address with a first line,
// a city, a two-letter US state code and a five- or nine-digit zip. Lengths
// follow the 837's NM1, N3 and N4 elements. Errors name the field under
// "subscriber.", never its value.
func (s Subscriber) Validate() error {
	for _, f := range []struct {
		name, v  string
		max      int
		optional bool
	}{
		{"subscriber.family", s.Family, 60, false},
		{"subscriber.given", s.Given, 35, false},
		{"subscriber.middle", s.Middle, 25, true},
		{"subscriber.suffix", s.Suffix, 10, true},
		{"subscriber.address.line1", s.Address.Line1, 55, false},
		{"subscriber.address.line2", s.Address.Line2, 55, true},
		{"subscriber.address.city", s.Address.City, 30, false},
	} {
		if !text(f.v, f.max, f.optional) {
			if f.optional {
				return fieldErr(f.name, fmt.Sprintf("must be empty or up to %d printable characters without * ~ : ^", f.max))
			}
			return fieldErr(f.name, fmt.Sprintf("must be 1 to %d printable characters without * ~ : ^", f.max))
		}
	}
	if !s.DateOfBirth.IsZero() && !isDate(s.DateOfBirth) {
		return fieldErr("subscriber.date_of_birth", "must be a UTC date when given")
	}
	if s.Sex != SexMale && s.Sex != SexFemale && s.Sex != SexUnknown {
		return fieldErr("subscriber.sex", "must be M, F or U")
	}
	if !ValidState(s.Address.State) {
		return fieldErr("subscriber.address.state", "must be a two-letter US state code")
	}
	if !ValidZip(s.Address.Zip) {
		return fieldErr("subscriber.address.zip", "must be 5 or 9 digits")
	}
	return nil
}

// printableNoSeparators reports whether s is printable ASCII without the
// characters X12 uses as separators.
func printableNoSeparators(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e || c == '*' || c == '~' || c == ':' || c == '^' {
			return false
		}
	}
	return true
}
