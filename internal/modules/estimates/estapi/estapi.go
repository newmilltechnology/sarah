// Package estapi is the published boundary of the Estimates module (Good
// Faith Estimates and superbills).
//
// Other modules, payments and claims first, import this package and never
// the module's tables. It holds value types and interfaces only: no storage,
// no database, no network. The service-line shape here is the one a claim
// line (837P) needs, so superbills and claims share it.
//
// Access is denied by default: every method of FeeSchedule takes a tenant
// and an actor, and an implementation that does not explicitly allow that
// actor refuses.
package estapi

import (
	"context"
	"errors"
	"strconv"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Date is a calendar date with no time zone: a date of service, a date of
// birth, a scheduling date. Deadlines in 45 CFR 149.610 are counted in days,
// so dates are kept apart from instants.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// ErrBadDate is returned by ParseDate for anything that is not a real
// YYYY-MM-DD date.
var ErrBadDate = errors.New("estimates: not a valid date")

func (d Date) t() time.Time { return time.Date(d.Year, d.Month, d.Day, 12, 0, 0, 0, time.UTC) }

// Valid reports whether d is a real calendar date between 1900 and 2200.
func (d Date) Valid() bool {
	if d.Year < 1900 || d.Year > 2200 || d.Month < time.January || d.Month > time.December || d.Day < 1 {
		return false
	}
	t := d.t()
	return t.Year() == d.Year && t.Month() == d.Month && t.Day() == d.Day
}

// IsZero reports whether d is the zero Date.
func (d Date) IsZero() bool { return d == Date{} }

// String returns d as YYYY-MM-DD.
func (d Date) String() string {
	return pad(d.Year, 4) + "-" + pad(int(d.Month), 2) + "-" + pad(d.Day, 2)
}

func pad(n, w int) string {
	s := strconv.Itoa(n)
	for len(s) < w {
		s = "0" + s
	}
	return s
}

// Before reports whether d is earlier than o.
func (d Date) Before(o Date) bool { return d.t().Before(o.t()) }

// After reports whether d is later than o.
func (d Date) After(o Date) bool { return o.Before(d) }

// AddDays returns the date n days after d (n may be negative).
func (d Date) AddDays(n int) Date { return fromTime(d.t().AddDate(0, 0, n)) }

// AddMonths returns the date n months after d, normalized as time.AddDate
// does.
func (d Date) AddMonths(n int) Date { return fromTime(d.t().AddDate(0, n, 0)) }

// Weekday returns the day of the week of d.
func (d Date) Weekday() time.Weekday { return d.t().Weekday() }

func fromTime(t time.Time) Date { return Date{Year: t.Year(), Month: t.Month(), Day: t.Day()} }

// ParseDate parses "YYYY-MM-DD" and nothing else.
func ParseDate(s string) (Date, error) {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return Date{}, ErrBadDate
	}
	y, e1 := digits(s[0:4])
	m, e2 := digits(s[5:7])
	dd, e3 := digits(s[8:10])
	if !e1 || !e2 || !e3 {
		return Date{}, ErrBadDate
	}
	d := Date{Year: y, Month: time.Month(m), Day: dd}
	if !d.Valid() {
		return Date{}, ErrBadDate
	}
	return d, nil
}

func digits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}

// DateOf returns the calendar date of t in loc (UTC when loc is nil).
func DateOf(t time.Time, loc *time.Location) Date {
	if loc == nil {
		loc = time.UTC
	}
	return fromTime(t.In(loc))
}

// MaxDiagnoses is the most ICD-10-CM codes one document lists (the 837P
// claim limit), and the pointers of a line refer into that list.
const MaxDiagnoses = 12

// Sentinel errors for service lines. The text names the rule, never the
// value.
var (
	ErrLineDate       = errors.New("estimates: date of service is not a valid date")
	ErrLineCode       = errors.New("estimates: service code is not a CPT or HCPCS code")
	ErrLineModifiers  = errors.New("estimates: modifiers must be at most 4 of 2 upper-case letters or digits")
	ErrLineUnits      = errors.New("estimates: units must be 1 to 99")
	ErrLineCharge     = errors.New("estimates: charge must be 0 to 10,000,000 cents")
	ErrLinePOS        = errors.New("estimates: place of service must be 2 digits")
	ErrLinePointers   = errors.New("estimates: diagnosis pointers must be at most 4 distinct entries into the diagnosis list")
	ErrLineNPI        = errors.New("estimates: rendering NPI is not a valid NPI")
	ErrDiagnosisCount = errors.New("estimates: diagnosis list is longer than 12")
)

// MaxChargeCents is the largest charge a line may carry.
const MaxChargeCents = 10_000_000

// ServiceLine is one billed or estimated item: what an 837P service line
// needs. Money is integer cents, USD.
type ServiceLine struct {
	DateOfService  Date
	Code           string   // CPT or HCPCS Level II
	Modifiers      []string // up to 4
	Units          int
	ChargeCents    int64  // per unit
	PlaceOfService string // 2 digits, CMS place of service code
	DiagPointers   []int  // 1-based, into the document's diagnosis list
	RenderingNPI   string // empty or a valid NPI
}

// Validate checks l against a document whose diagnosis list has diagCount
// codes.
func (l ServiceLine) Validate(diagCount int) error {
	if diagCount < 0 || diagCount > MaxDiagnoses {
		return ErrDiagnosisCount
	}
	if !l.DateOfService.Valid() {
		return ErrLineDate
	}
	if !ValidServiceCode(l.Code) {
		return ErrLineCode
	}
	if len(l.Modifiers) > 4 {
		return ErrLineModifiers
	}
	for _, m := range l.Modifiers {
		if len(m) != 2 || !upperAlnum(m) {
			return ErrLineModifiers
		}
	}
	if l.Units < 1 || l.Units > 99 {
		return ErrLineUnits
	}
	if l.ChargeCents < 0 || l.ChargeCents > MaxChargeCents {
		return ErrLineCharge
	}
	if len(l.PlaceOfService) != 2 || !allDigits(l.PlaceOfService) {
		return ErrLinePOS
	}
	if len(l.DiagPointers) > 4 {
		return ErrLinePointers
	}
	seen := map[int]bool{}
	for _, p := range l.DiagPointers {
		if p < 1 || p > diagCount || seen[p] {
			return ErrLinePointers
		}
		seen[p] = true
	}
	if l.RenderingNPI != "" && !ValidNPI(l.RenderingNPI) {
		return ErrLineNPI
	}
	return nil
}

// TotalCents is Units times ChargeCents.
func (l ServiceLine) TotalCents() int64 { return int64(l.Units) * l.ChargeCents }

// ValidServiceCode reports whether s is a CPT code (5 digits, or 4 digits
// then F, T or U) or a HCPCS Level II code (a letter A to V then 4 digits).
func ValidServiceCode(s string) bool {
	if len(s) != 5 {
		return false
	}
	if allDigits(s) {
		return true
	}
	if allDigits(s[:4]) && (s[4] == 'F' || s[4] == 'T' || s[4] == 'U') {
		return true
	}
	return s[0] >= 'A' && s[0] <= 'V' && allDigits(s[1:])
}

// ValidNPI reports whether s is a 10-digit National Provider Identifier
// whose last digit is the Luhn check digit over the prefix 80840 and the
// first 9 digits (the CMS NPI check-digit rule).
func ValidNPI(s string) bool {
	if len(s) != 10 || !allDigits(s) {
		return false
	}
	return NPICheckDigit(s[:9]) == s[9]
}

// NPICheckDigit returns the check digit for the first 9 digits of an NPI.
// It returns 0 for input that is not 9 digits.
func NPICheckDigit(first9 string) byte {
	if len(first9) != 9 || !allDigits(first9) {
		return 0
	}
	// Luhn over "80840"+first9, doubling every second digit from the right,
	// starting with the rightmost (the check digit is not yet present).
	full := "80840" + first9
	sum := 0
	double := true
	for i := len(full) - 1; i >= 0; i-- {
		d := int(full[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return byte('0' + (10-sum%10)%10)
}

// ValidICD10CM checks the shape of an ICD-10-CM code only, with no code
// list: a letter, a digit, a digit or letter, then optionally a dot and 1 to
// 4 letters or digits; upper case. A code written without the dot is also
// accepted when it is 3 to 7 characters of the same shape.
func ValidICD10CM(s string) bool {
	if len(s) < 3 || len(s) > 8 {
		return false
	}
	if !(s[0] >= 'A' && s[0] <= 'Z') || !(s[1] >= '0' && s[1] <= '9') || !upperAlnum(s[2:3]) {
		return false
	}
	rest := s[3:]
	if rest == "" {
		return true
	}
	if rest[0] == '.' {
		rest = rest[1:]
		return len(rest) >= 1 && len(rest) <= 4 && upperAlnum(rest)
	}
	return len(s) <= 7 && upperAlnum(rest)
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func upperAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9') && !(c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return s != ""
}

// FeeService is one entry of a clinic's fee schedule as other modules see
// it: the service code, the clinic's own plain label, the self-pay price per
// unit in cents and the usual number of units. Only active entries are ever
// returned through FeeSchedule.
type FeeService struct {
	Code         string
	Label        string
	PriceCents   int64
	DefaultUnits int
	Active       bool
}

// FeeSchedule is the read side of the clinic's fee schedule. Every
// implementation checks permission and writes the audit event. A code that
// does not exist and a code the actor may not see both return ErrNotFound.
type FeeSchedule interface {
	// ListServices returns the active fee entries of tenantID.
	ListServices(ctx context.Context, tenantID string, actor authz.Actor) ([]FeeService, error)
	// GetService returns the active entry for code.
	GetService(ctx context.Context, tenantID string, actor authz.Actor, code string) (FeeService, error)
	// PriceForAppointmentType returns the active entry mapped to a
	// scheduling appointment type, and false when none is mapped.
	PriceForAppointmentType(ctx context.Context, tenantID string, actor authz.Actor, appointmentTypeID string) (FeeService, bool, error)
}

// ErrNotFound means the entry does not exist or must not be revealed. Its
// text is the not-found code and carries no code, label or price.
var ErrNotFound error = &phiguard.ClientError{Code: phiguard.ErrNotFound}

// Events published by the Estimates module. They carry ids only.
const (
	EventGFEIssued       = "gfe.issued"
	EventGFESuperseded   = "gfe.superseded"
	EventSuperbillIssued = "superbill.issued"
)

// DocEvent is the event an issued or superseded document produces: ids and
// a time, never a name, a code or an amount.
type DocEvent struct {
	Name       string
	TenantID   string
	ClientID   string
	DocumentID string
	At         time.Time
}
