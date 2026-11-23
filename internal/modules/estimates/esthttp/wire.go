package esthttp

import (
	"time"

	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/due"
	"newmill-platform/internal/modules/estimates/estapi"
)

// Wire forms. Money is integer cents; dates are "YYYY-MM-DD".

type feeJSON struct {
	ID                string `json:"id,omitempty"`
	AppointmentTypeID string `json:"appointment_type_id"`
	Code              string `json:"code"`
	Label             string `json:"label"`
	PriceCents        int64  `json:"price_cents"`
	DefaultUnits      int    `json:"default_units"`
	Active            bool   `json:"active"`
}

func feeOut(f estimates.FeeEntry) feeJSON {
	return feeJSON{ID: f.ID, AppointmentTypeID: f.AppointmentTypeID, Code: f.Code, Label: f.Label,
		PriceCents: f.PriceCents, DefaultUnits: f.DefaultUnits, Active: f.Active}
}

func (f feeJSON) in() estimates.FeeEntry {
	return estimates.FeeEntry{ID: f.ID, AppointmentTypeID: f.AppointmentTypeID, Code: f.Code, Label: f.Label,
		PriceCents: f.PriceCents, DefaultUnits: f.DefaultUnits, Active: f.Active}
}

type identityJSON struct {
	LegalName    string `json:"legal_name"`
	NPI          string `json:"npi"`
	TIN          string `json:"tin"`
	AddressLine1 string `json:"address_line1"`
	AddressLine2 string `json:"address_line2"`
	City         string `json:"city"`
	State        string `json:"state"`
	Postal       string `json:"postal"`
	Phone        string `json:"phone"`
	DefaultPOS   string `json:"default_pos"`
}

type clinicianJSON struct {
	UserID       string `json:"user_id"`
	NPI          string `json:"npi"`
	LicenceType  string `json:"licence_type"`
	LicenceState string `json:"licence_state"`
	Taxonomy     string `json:"taxonomy"`
}

type selfPayJSON struct {
	SelfPay bool `json:"self_pay"`
	Set     bool `json:"set"`
	// ClaimsFiled is an answer only: unset, and the Claims module will file
	// claims for the client, so they are not self-pay.
	ClaimsFiled bool `json:"claims_filed,omitempty"`
}

type lineJSON struct {
	RenderingClinicianID string   `json:"rendering_clinician_id,omitempty"`
	AppointmentRef       string   `json:"appointment_id,omitempty"`
	DateOfService        string   `json:"date_of_service"`
	Code                 string   `json:"code"`
	Modifiers            []string `json:"modifiers"`
	Label                string   `json:"label"`
	Units                int      `json:"units"`
	ChargeCents          int64    `json:"charge_cents"`
	PlaceOfService       string   `json:"place_of_service"`
	DiagPointers         []int    `json:"diag_pointers"`
	RenderingNPI         string   `json:"rendering_npi,omitempty"`
	PaidCents            int64    `json:"paid_cents,omitempty"`
}

func (l lineJSON) service() (estapi.ServiceLine, bool) {
	d, err := estapi.ParseDate(l.DateOfService)
	if err != nil {
		return estapi.ServiceLine{}, false
	}
	return estapi.ServiceLine{DateOfService: d, Code: l.Code, Modifiers: l.Modifiers, Units: l.Units,
		ChargeCents: l.ChargeCents, PlaceOfService: l.PlaceOfService, DiagPointers: l.DiagPointers}, true
}

func lineOut(l estapi.ServiceLine) lineJSON {
	mods, ptrs := l.Modifiers, l.DiagPointers
	if mods == nil {
		mods = []string{}
	}
	if ptrs == nil {
		ptrs = []int{}
	}
	return lineJSON{DateOfService: l.DateOfService.String(), Code: l.Code, Modifiers: mods, Units: l.Units,
		ChargeCents: l.ChargeCents, PlaceOfService: l.PlaceOfService, DiagPointers: ptrs, RenderingNPI: l.RenderingNPI}
}

type scopeJSON struct {
	Every string `json:"every"`
	Count int    `json:"count"`
	From  string `json:"from"`
	To    string `json:"to"`
}

type gfeIssueJSON struct {
	PrimaryService string     `json:"primary_service"`
	ScheduledOn    string     `json:"scheduled_on"`
	Recurring      *scopeJSON `json:"recurring"`
	Diagnoses      []string   `json:"diagnoses"`
	Lines          []lineJSON `json:"lines"`
	DueBy          string     `json:"due_by"`
	Delivery       string     `json:"delivery"`
	SupersedesID   string     `json:"supersedes_id"`
}

type gfeJSON struct {
	ID             string     `json:"id"`
	ClientID       string     `json:"client_id"`
	ClientName     string     `json:"client_name"`
	ClientDOB      string     `json:"client_dob"`
	PrimaryService string     `json:"primary_service"`
	ScheduledOn    string     `json:"scheduled_on"`
	Recurring      *scopeJSON `json:"recurring"`
	Diagnoses      []string   `json:"diagnoses"`
	Lines          []lineJSON `json:"lines"`
	TotalCents     int64      `json:"total_cents"`
	Status         string     `json:"status"`
	DueBy          string     `json:"due_by"`
	IssuedAt       *time.Time `json:"issued_at"`
	Delivery       string     `json:"delivery"`
	SupersedesID   string     `json:"supersedes_id"`
	DocSHA256      string     `json:"doc_sha256"`
}

func optDate(d *estapi.Date) string {
	if d == nil {
		return ""
	}
	return d.String()
}

func gfeOut(g estimates.GFE) gfeJSON {
	out := gfeJSON{ID: g.ID, ClientID: g.ClientRef, ClientName: g.ClientName, ClientDOB: g.ClientDOB.String(),
		PrimaryService: g.PrimaryService, ScheduledOn: optDate(g.ScheduledOn), Diagnoses: g.Diagnoses,
		TotalCents: g.TotalCents(), Status: string(g.Status), DueBy: optDate(g.DueBy), IssuedAt: g.IssuedAt,
		Delivery: g.Delivery, SupersedesID: g.SupersedesID, DocSHA256: g.DocSHA256, Lines: []lineJSON{}}
	if out.Diagnoses == nil {
		out.Diagnoses = []string{}
	}
	if r := g.Recurring; r != nil {
		out.Recurring = &scopeJSON{Every: r.Every, Count: r.Count, From: r.From.String(), To: r.To.String()}
	}
	for _, l := range g.Lines {
		lj := lineOut(l.Line)
		lj.RenderingClinicianID, lj.Label = l.RenderingClinicianID, l.Label
		out.Lines = append(out.Lines, lj)
	}
	return out
}

type sbIssueJSON struct {
	PeriodFrom string     `json:"period_from"`
	PeriodTo   string     `json:"period_to"`
	Diagnoses  []string   `json:"diagnoses"`
	Lines      []lineJSON `json:"lines"`
}

type sbJSON struct {
	ID             string     `json:"id"`
	ClientID       string     `json:"client_id"`
	ClientName     string     `json:"client_name"`
	ClientDOB      string     `json:"client_dob"`
	ClientAddress  string     `json:"client_address"`
	PeriodFrom     string     `json:"period_from"`
	PeriodTo       string     `json:"period_to"`
	Diagnoses      []string   `json:"diagnoses"`
	Lines          []lineJSON `json:"lines"`
	TotalCents     int64      `json:"total_cents"`
	TotalPaidCents int64      `json:"total_paid_cents"`
	IssuedAt       *time.Time `json:"issued_at"`
	DocSHA256      string     `json:"doc_sha256"`
}

func sbOut(s estimates.Superbill) sbJSON {
	out := sbJSON{ID: s.ID, ClientID: s.ClientRef, ClientName: s.ClientName, ClientDOB: s.ClientDOB.String(),
		ClientAddress: s.ClientAddress, PeriodFrom: s.PeriodFrom.String(), PeriodTo: s.PeriodTo.String(),
		Diagnoses: s.Diagnoses, TotalCents: s.TotalCents(), TotalPaidCents: s.TotalPaidCents(), IssuedAt: s.IssuedAt,
		DocSHA256: s.DocSHA256, Lines: []lineJSON{}}
	if out.Diagnoses == nil {
		out.Diagnoses = []string{}
	}
	for _, l := range s.Lines {
		lj := lineOut(l.Line)
		lj.AppointmentRef, lj.Label, lj.PaidCents = l.AppointmentRef, l.Label, l.PaidCents
		out.Lines = append(out.Lines, lj)
	}
	return out
}

type dueJSON struct {
	AppointmentID string `json:"appointment_id"`
	ClientID      string `json:"client_id"`
	TypeID        string `json:"type_id"`
	BookedOn      string `json:"booked_on"`
	ServiceOn     string `json:"service_on"`
	DueBy         string `json:"due_by"`
	Rule          string `json:"rule"`
	Overdue       bool   `json:"overdue"`
}

func dueOut(it due.Item) dueJSON {
	return dueJSON{AppointmentID: it.AppointmentID, ClientID: it.ClientRef, TypeID: it.TypeID,
		BookedOn: it.BookedOn.String(), ServiceOn: it.ServiceOn.String(), DueBy: it.Due.By.String(),
		Rule: it.Due.Rule, Overdue: it.Overdue}
}
