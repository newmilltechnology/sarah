// Package estimates is the Estimates module: No Surprises Act Good Faith
// Estimates for uninsured or self-pay clients (45 CFR 149.610) and
// superbills, the itemized statements a self-pay client sends to their
// insurer.
//
// Privacy: a client is referred to by ClientRef, the id of the client
// record; the name and date of birth printed on an issued document are a
// snapshot kept with it, because an issued estimate is part of the medical
// record and must be reproducible (149.610(f)). This module never reads
// another module's tables. Instants are UTC; calendar dates are
// estapi.Date. Money is integer cents, USD.
//
// This package holds types and rules only: no database, no network.
package estimates

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"newmill-platform/internal/modules/estimates/estapi"
)

// GFEStatus is the lifecycle status of a Good Faith Estimate.
type GFEStatus string

// The statuses. An issued estimate is never changed: a correction is a new
// estimate that supersedes it.
const (
	Draft      GFEStatus = "draft"
	Issued     GFEStatus = "issued"
	Superseded GFEStatus = "superseded"
)

// ErrInvalidTransition is the single error Transition returns for a move
// that is not allowed.
var ErrInvalidTransition = errors.New("estimates: invalid status transition")

// Transition checks a status move: draft to issued, issued to superseded,
// nothing else.
func Transition(from, to GFEStatus) error {
	if (from == Draft && to == Issued) || (from == Issued && to == Superseded) {
		return nil
	}
	return ErrInvalidTransition
}

// Validation errors. The text names the rule, never the value.
var (
	ErrClientRef      = errors.New("estimates: client ref is not a uuid")
	ErrClientName     = errors.New("estimates: client name must be 1 to 200 characters")
	ErrClientDOB      = errors.New("estimates: date of birth is not a valid date")
	ErrClientAddress  = errors.New("estimates: client address must be 1 to 500 characters")
	ErrPrimaryService = errors.New("estimates: primary service must be 1 to 500 characters")
	ErrLineCount      = errors.New("estimates: wrong number of lines")
	ErrLabel          = errors.New("estimates: label must be 1 to 200 characters")
	ErrDiagnoses      = errors.New("estimates: diagnoses must be at most 12 distinct ICD-10-CM codes")
	ErrRecurring      = errors.New("estimates: recurring scope is not valid or exceeds 12 months")
	ErrPeriod         = errors.New("estimates: period is not valid or a line falls outside it")
	ErrPaid           = errors.New("estimates: paid amount must be 0 to the line's charge")
	ErrClinician      = errors.New("estimates: rendering clinician is not a uuid")
	ErrNPI            = errors.New("estimates: NPI is not valid")
	ErrTIN            = errors.New("estimates: TIN must be 9 digits")
	ErrState          = errors.New("estimates: state must be 2 upper-case letters")
	ErrPostal         = errors.New("estimates: postal code must be 5 digits or 5+4")
	ErrPOS            = errors.New("estimates: place of service must be 2 digits")
	ErrTaxonomy       = errors.New("estimates: taxonomy must be 10 letters or digits ending in X")
	ErrPrice          = errors.New("estimates: price must be 0 to 10,000,000 cents")
	ErrUnits          = errors.New("estimates: default units must be 1 to 99")
	ErrCode           = errors.New("estimates: service code is not a CPT or HCPCS code")
	ErrAppointment    = errors.New("estimates: appointment type is not a uuid")
	ErrRequired       = errors.New("estimates: a required field is empty")
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isUUID(s string) bool { return uuidRE.MatchString(s) }

func runesIn(s string, lo, hi int) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(s))
	return utf8.ValidString(s) && n >= lo && n <= hi
}

// RecurringScope is the expected scope of recurring care on one estimate
// (149.610(b)(1)(x)): how often, how many, from when to when, at most 12
// months.
type RecurringScope struct {
	Every string // "week", "two_weeks" or "month"
	Count int
	From  estapi.Date
	To    estapi.Date
}

// Validate checks the scope, including the 12-month limit of
// 149.610(b)(1)(x)(B).
func (r RecurringScope) Validate() error {
	switch r.Every {
	case "week", "two_weeks", "month":
	default:
		return ErrRecurring
	}
	if r.Count < 1 || r.Count > 60 || !r.From.Valid() || !r.To.Valid() || r.To.Before(r.From) {
		return ErrRecurring
	}
	if r.To.After(r.From.AddMonths(12)) {
		return ErrRecurring
	}
	return nil
}

// GFE is a Good Faith Estimate.
type GFE struct {
	ID             string
	TenantID       string
	ClientRef      string
	ClientName     string      // snapshot printed on the estimate
	ClientDOB      estapi.Date // snapshot printed on the estimate
	PrimaryService string
	ScheduledOn    *estapi.Date
	Recurring      *RecurringScope
	Diagnoses      []string // ICD-10-CM, at most 12; lines point into it
	Lines          []GFELine
	Status         GFEStatus
	DueBy          *estapi.Date
	IssuedAt       *time.Time
	Delivery       string // "paper" or "electronic", as the client asked
	SupersedesID   string
	DocSHA256      string
	Synthetic      bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// GFELine is one estimated item, by the clinician expected to render it.
type GFELine struct {
	RenderingClinicianID string
	Line                 estapi.ServiceLine
	Label                string // the clinic's plain description
}

// ExpectedCents is the line's expected charge: units times price.
func (l GFELine) ExpectedCents() int64 { return l.Line.TotalCents() }

// TotalCents is the sum of the expected charges.
func (g GFE) TotalCents() int64 {
	var t int64
	for _, l := range g.Lines {
		t += l.ExpectedCents()
	}
	return t
}

func validDiagnoses(d []string) error {
	if len(d) > estapi.MaxDiagnoses {
		return ErrDiagnoses
	}
	seen := map[string]bool{}
	for _, c := range d {
		if !estapi.ValidICD10CM(c) || seen[c] {
			return ErrDiagnoses
		}
		seen[c] = true
	}
	return nil
}

func validClient(ref, name string, dob estapi.Date) error {
	if !isUUID(ref) {
		return ErrClientRef
	}
	if !runesIn(name, 1, 200) {
		return ErrClientName
	}
	if !dob.Valid() {
		return ErrClientDOB
	}
	return nil
}

// ValidateForIssue checks everything 149.610(c)(1) needs from the estimate
// itself before it may be issued.
func (g GFE) ValidateForIssue() error {
	if err := validClient(g.ClientRef, g.ClientName, g.ClientDOB); err != nil {
		return err
	}
	if !runesIn(g.PrimaryService, 1, 500) {
		return ErrPrimaryService
	}
	if g.ScheduledOn != nil && !g.ScheduledOn.Valid() {
		return estapi.ErrLineDate
	}
	if len(g.Lines) < 1 || len(g.Lines) > 50 {
		return ErrLineCount
	}
	if err := validDiagnoses(g.Diagnoses); err != nil {
		return err
	}
	for _, l := range g.Lines {
		if !isUUID(l.RenderingClinicianID) {
			return ErrClinician
		}
		if !runesIn(l.Label, 1, 200) {
			return ErrLabel
		}
		if err := l.Line.Validate(len(g.Diagnoses)); err != nil {
			return err
		}
	}
	if g.Recurring != nil {
		if err := g.Recurring.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Superbill is an itemized statement of services and payments for a
// period, for the client to send to their insurer.
type Superbill struct {
	ID            string
	TenantID      string
	ClientRef     string
	ClientName    string
	ClientDOB     estapi.Date
	ClientAddress string
	PeriodFrom    estapi.Date
	PeriodTo      estapi.Date
	Diagnoses     []string
	Lines         []SuperbillLine
	IssuedAt      *time.Time
	DocSHA256     string
	Synthetic     bool
	CreatedAt     time.Time
}

// SuperbillLine is one service given, with what was paid for it.
type SuperbillLine struct {
	AppointmentRef string
	Line           estapi.ServiceLine
	Label          string
	PaidCents      int64
}

// TotalCents is the sum of the line charges.
func (s Superbill) TotalCents() int64 {
	var t int64
	for _, l := range s.Lines {
		t += l.Line.TotalCents()
	}
	return t
}

// TotalPaidCents is the sum of the amounts paid.
func (s Superbill) TotalPaidCents() int64 {
	var t int64
	for _, l := range s.Lines {
		t += l.PaidCents
	}
	return t
}

// ValidateForIssue checks a superbill before it is issued.
func (s Superbill) ValidateForIssue() error {
	if err := validClient(s.ClientRef, s.ClientName, s.ClientDOB); err != nil {
		return err
	}
	if !runesIn(s.ClientAddress, 1, 500) {
		return ErrClientAddress
	}
	if !s.PeriodFrom.Valid() || !s.PeriodTo.Valid() || s.PeriodTo.Before(s.PeriodFrom) {
		return ErrPeriod
	}
	if len(s.Lines) < 1 || len(s.Lines) > 200 {
		return ErrLineCount
	}
	if err := validDiagnoses(s.Diagnoses); err != nil {
		return err
	}
	for _, l := range s.Lines {
		if !runesIn(l.Label, 1, 200) {
			return ErrLabel
		}
		if err := l.Line.Validate(len(s.Diagnoses)); err != nil {
			return err
		}
		if l.Line.DateOfService.Before(s.PeriodFrom) || l.Line.DateOfService.After(s.PeriodTo) {
			return ErrPeriod
		}
		if l.PaidCents < 0 || l.PaidCents > l.Line.TotalCents() {
			return ErrPaid
		}
	}
	return nil
}

// FeeEntry is one line of a clinic's fee schedule. AppointmentTypeID, when
// set, is the scheduling appointment type this entry prices.
type FeeEntry struct {
	ID                string
	TenantID          string
	AppointmentTypeID string
	Code              string
	Label             string
	PriceCents        int64
	DefaultUnits      int
	Active            bool
}

// Validate checks a fee entry.
func (f FeeEntry) Validate() error {
	if f.AppointmentTypeID != "" && !isUUID(f.AppointmentTypeID) {
		return ErrAppointment
	}
	if !estapi.ValidServiceCode(f.Code) {
		return ErrCode
	}
	if !runesIn(f.Label, 1, 200) {
		return ErrLabel
	}
	if f.PriceCents < 0 || f.PriceCents > estapi.MaxChargeCents {
		return ErrPrice
	}
	if f.DefaultUnits < 1 || f.DefaultUnits > 99 {
		return ErrUnits
	}
	return nil
}

// BillingIdentity is how the clinic appears on its documents.
type BillingIdentity struct {
	TenantID     string
	LegalName    string
	NPI          string // type 2, the organization
	TIN          string // 9 digits; P1 so it never reaches a log
	AddressLine1 string
	AddressLine2 string
	City         string
	State        string
	Postal       string
	Phone        string
	DefaultPOS   string
}

// NormalizeTIN returns the digits of a TIN written as "123456789" or
// "12-3456789", or "" when it is neither.
func NormalizeTIN(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 10 && s[2] == '-' {
		s = s[:2] + s[3:]
	}
	if len(s) != 9 {
		return ""
	}
	for i := 0; i < 9; i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	return s
}

var (
	stateRE  = regexp.MustCompile(`^[A-Z]{2}$`)
	postalRE = regexp.MustCompile(`^[0-9]{5}(-[0-9]{4})?$`)
	posRE    = regexp.MustCompile(`^[0-9]{2}$`)
	taxRE    = regexp.MustCompile(`^[0-9A-Z]{9}X$`)
)

// Validate checks the billing identity. TIN may be written with the hyphen.
func (b BillingIdentity) Validate() error {
	if !runesIn(b.LegalName, 1, 200) || !runesIn(b.AddressLine1, 1, 200) || !runesIn(b.City, 1, 100) {
		return ErrRequired
	}
	if !estapi.ValidNPI(b.NPI) {
		return ErrNPI
	}
	if NormalizeTIN(b.TIN) == "" {
		return ErrTIN
	}
	if !stateRE.MatchString(b.State) {
		return ErrState
	}
	if !postalRE.MatchString(b.Postal) {
		return ErrPostal
	}
	if !posRE.MatchString(b.DefaultPOS) {
		return ErrPOS
	}
	return nil
}

// ClinicianBilling is a clinician's billing details.
type ClinicianBilling struct {
	TenantID     string
	UserID       string
	NPI          string // type 1, the individual
	LicenceType  string
	LicenceState string
	Taxonomy     string
}

// Validate checks a clinician's billing details.
func (c ClinicianBilling) Validate() error {
	if !isUUID(c.UserID) {
		return ErrClinician
	}
	if !estapi.ValidNPI(c.NPI) {
		return ErrNPI
	}
	if c.LicenceState != "" && !stateRE.MatchString(c.LicenceState) {
		return ErrState
	}
	if c.Taxonomy != "" && !taxRE.MatchString(c.Taxonomy) {
		return ErrTaxonomy
	}
	return nil
}
