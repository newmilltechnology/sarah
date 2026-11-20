// Package docs renders the two documents a clinic hands a client: the Good
// Faith Estimate (45 CFR 149.610(c)) and the superbill.
//
// Each is one self-contained HTML page: the stylesheet is inlined, and there
// is no script, no external link, image or font. The window prints it or
// saves it as PDF with Windows' own print. These are clinic-facing documents:
// they carry the clinic's name and details only, and nothing of New Mill.
//
// Rendering is deterministic, so the hash of an issued document (doc_sha256)
// identifies exactly what the client was given. No clock is read here.
package docs

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"html/template"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

// The disclaimers of a Good Faith Estimate, covering 45 CFR 149.610(c)(1)
// (vi), (viii), (ix), (x) and (xi). The dispute paragraph follows CMS's model
// Good Faith Estimate form (OMB 0938-1433). Counsel reviews this wording
// before any clinic uses it, so it is kept in this one place.
const (
	// DisclaimerSeparate is filled with the clinic's legal name and phone.
	DisclaimerSeparate = "Separate Good Faith Estimates will be issued for any items or services listed as scheduled separately. Those estimates are not included here. To ask for one, contact %s at %s."
	DisclaimerOther    = "There may be other items or services we recommend for you that are not included in this estimate because they must be scheduled separately. Ask us for a Good Faith Estimate for them."
	DisclaimerEstimate = "This Good Faith Estimate shows the costs of items and services that are reasonably expected for your health care needs. The estimate is based on information known at the time it was created. It is only an estimate: the items, services and charges you actually receive may be different."
	DisclaimerDispute  = "If you are billed for more than this Good Faith Estimate, you may have the right to dispute the bill. You may contact the health care provider or facility listed to let them know the billed charges are higher than the Good Faith Estimate. You can ask them to update the bill to match the Good Faith Estimate, ask to negotiate the bill, or ask if there is financial assistance available. You may also start a dispute resolution process with the U.S. Department of Health and Human Services (HHS) if your bill is $400 or more above this Good Faith Estimate for any provider or facility. If you choose to use the dispute resolution process, you must start the dispute process within 120 calendar days (about 4 months) of the date on the original bill. There is a $25 fee to use the dispute process. If the agency reviewing your dispute agrees with you, you will have to pay the price on this Good Faith Estimate, reduced by the $25 fee. If the agency disagrees with you and agrees with the health care provider or facility, you will have to pay the higher amount. To learn more and get a form to start the process, go to www.cms.gov/nosurprises/consumers or call 1-800-985-3059. Starting a dispute will not affect the quality of the care you receive."
	DisclaimerContract = "This Good Faith Estimate is not a contract and does not require you to obtain the items or services listed from any of the providers or facilities identified in it."
	DisclaimerKeep     = "Keep a copy of this Good Faith Estimate in a safe place or take pictures of it. You may need it if you are billed a higher amount."
	SuperbillNote      = "This statement is provided so you may request reimbursement from your health plan. Payment was made directly to the provider."
)

// Errors. The text names the rule, never a value.
var (
	ErrNotReady        = errors.New("docs: document is not valid for issue")
	ErrUnknownProvider = errors.New("docs: a line names a provider that was not supplied")
	ErrClinic          = errors.New("docs: clinic billing identity is not valid")
)

//go:embed gfe.html.tmpl
var gfeSrc string

//go:embed superbill.html.tmpl
var superbillSrc string

//go:embed print.css
var printCSS string

var funcs = template.FuncMap{
	"money":   Money,
	"date":    LongDate,
	"join":    strings.Join,
	"short":   func(id string) string { return firstN(id, 8) },
	"inc":     func(i int) int { return i + 1 },
	"ptrs":    pointers,
	"css":     func() template.CSS { return template.CSS(printCSS) },
	"every":   everyText,
	"nonzero": func(n int64) bool { return n != 0 },
}

var (
	gfeTmpl       = template.Must(template.New("gfe").Funcs(funcs).Parse(gfeSrc))
	superbillTmpl = template.Must(template.New("superbill").Funcs(funcs).Parse(superbillSrc))
)

// Clinic is the clinic block printed at the top of each document.
type Clinic struct {
	LegalName    string
	NPI          string
	TIN          string // printed as 12-3456789
	AddressLines []string
	Phone        string
}

// ClinicFrom builds the clinic block from the billing identity.
func ClinicFrom(b estimates.BillingIdentity) (Clinic, error) {
	if err := b.Validate(); err != nil {
		return Clinic{}, ErrClinic
	}
	tin := estimates.NormalizeTIN(b.TIN)
	lines := []string{b.AddressLine1}
	if strings.TrimSpace(b.AddressLine2) != "" {
		lines = append(lines, b.AddressLine2)
	}
	lines = append(lines, b.City+", "+b.State+" "+b.Postal)
	return Clinic{
		LegalName:    b.LegalName,
		NPI:          b.NPI,
		TIN:          tin[:2] + "-" + tin[2:],
		AddressLines: lines,
		Phone:        b.Phone,
	}, nil
}

// Provider is a rendering clinician named on a document.
type Provider struct {
	ID           string
	Name         string
	NPI          string
	LicenceType  string
	LicenceState string
}

func (p Provider) licence() string {
	return strings.TrimSpace(p.LicenceType + " " + p.LicenceState)
}

// Money prints integer cents as US dollars, such as "$1,234.56".
func Money(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	frac := strconv.FormatInt(cents%100, 10)
	if len(frac) == 1 {
		frac = "0" + frac
	}
	s := "$" + b.String() + "." + frac
	if neg {
		s = "-" + s
	}
	return s
}

// LongDate prints a date as "November 20, 2026".
func LongDate(d estapi.Date) string {
	return d.Month.String() + " " + strconv.Itoa(d.Day) + ", " + strconv.Itoa(d.Year)
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func pointers(p []int) string {
	parts := make([]string, len(p))
	for i, v := range p {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ", ")
}

// codesFor lists the diagnosis codes a line's pointers name, so each line
// shows its own applicable codes (149.610(c)(1)(iv)).
func codesFor(ptrs []int, diags []string) string {
	out := make([]string, 0, len(ptrs))
	for _, p := range ptrs {
		if p >= 1 && p <= len(diags) {
			out = append(out, diags[p-1])
		}
	}
	return strings.Join(out, ", ")
}

func everyText(e string) string {
	switch e {
	case "week":
		return "week"
	case "two_weeks":
		return "two weeks"
	case "month":
		return "month"
	}
	return ""
}

// SHA256Hex is the hex SHA-256 of a rendered document, stored with it.
func SHA256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type gfeRow struct {
	Code, Modifiers, Label string
	Diagnoses              string
	Units                  int
	UnitCents, TotalCents  int64
}

type gfeGroup struct {
	Provider   Provider
	Licence    string
	Rows       []gfeRow
	TotalCents int64
}

type gfeView struct {
	Clinic         Clinic
	ClientName     string
	ClientDOB      estapi.Date
	PrimaryService string
	ScheduledOn    *estapi.Date
	Recurring      *estimates.RecurringScope
	Diagnoses      []string
	Groups         []gfeGroup
	TotalCents     int64
	IssuedOn       estapi.Date
	ID             string
	Separate       string
	Other          string
	Estimate       string
	Dispute        string
	Contract       string
	Keep           string
}

// RenderGFE renders an estimate that passes ValidateForIssue; every line's
// clinician must be in providers.
func RenderGFE(g estimates.GFE, c Clinic, providers map[string]Provider, issuedOn estapi.Date) ([]byte, error) {
	if err := g.ValidateForIssue(); err != nil || !issuedOn.Valid() {
		return nil, ErrNotReady
	}
	byID := map[string]*gfeGroup{}
	for _, l := range g.Lines {
		p, ok := providers[l.RenderingClinicianID]
		if !ok {
			return nil, ErrUnknownProvider
		}
		grp := byID[p.ID+"\x00"+l.RenderingClinicianID]
		if grp == nil {
			grp = &gfeGroup{Provider: p, Licence: p.licence()}
			byID[p.ID+"\x00"+l.RenderingClinicianID] = grp
		}
		row := gfeRow{
			Code: l.Line.Code, Modifiers: strings.Join(l.Line.Modifiers, " "), Label: l.Label,
			Diagnoses: codesFor(l.Line.DiagPointers, g.Diagnoses),
			Units:     l.Line.Units, UnitCents: l.Line.ChargeCents, TotalCents: l.ExpectedCents(),
		}
		grp.Rows = append(grp.Rows, row)
		grp.TotalCents += row.TotalCents
	}
	groups := make([]gfeGroup, 0, len(byID))
	for _, grp := range byID {
		groups = append(groups, *grp)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Provider.Name != groups[j].Provider.Name {
			return groups[i].Provider.Name < groups[j].Provider.Name
		}
		return groups[i].Provider.ID < groups[j].Provider.ID
	})
	v := gfeView{
		Clinic: c, ClientName: g.ClientName, ClientDOB: g.ClientDOB, PrimaryService: g.PrimaryService,
		ScheduledOn: g.ScheduledOn, Recurring: g.Recurring, Diagnoses: g.Diagnoses, Groups: groups,
		TotalCents: g.TotalCents(), IssuedOn: issuedOn, ID: g.ID,
		Separate: strings.Replace(strings.Replace(DisclaimerSeparate, "%s", c.LegalName, 1), "%s", c.Phone, 1),
		Other:    DisclaimerOther, Estimate: DisclaimerEstimate, Dispute: DisclaimerDispute,
		Contract: DisclaimerContract, Keep: DisclaimerKeep,
	}
	var buf bytes.Buffer
	if err := gfeTmpl.Execute(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type sbRow struct {
	Date                        estapi.Date
	POS, Code, Modifiers, Label string
	Pointers                    string
	Units                       int
	ChargeCents, PaidCents      int64
	ProviderName, ProviderNPI   string
	position                    int
}

type sbView struct {
	Clinic                Clinic
	ClientName            string
	ClientDOB             estapi.Date
	ClientAddress         string
	PeriodFrom, PeriodTo  estapi.Date
	Diagnoses             []string
	Rows                  []sbRow
	TotalCents, PaidCents int64
	BalanceCents          int64
	IssuedOn              estapi.Date
	ID                    string
	Note                  string
}

// RenderSuperbill renders a superbill that passes ValidateForIssue; every
// line's rendering NPI must match a provider in providers.
func RenderSuperbill(s estimates.Superbill, c Clinic, providers map[string]Provider, issuedOn estapi.Date) ([]byte, error) {
	if err := s.ValidateForIssue(); err != nil || !issuedOn.Valid() {
		return nil, ErrNotReady
	}
	byNPI := map[string]Provider{}
	for _, p := range providers {
		byNPI[p.NPI] = p
	}
	rows := make([]sbRow, 0, len(s.Lines))
	for i, l := range s.Lines {
		p, ok := byNPI[l.Line.RenderingNPI]
		if !ok || l.Line.RenderingNPI == "" {
			return nil, ErrUnknownProvider
		}
		rows = append(rows, sbRow{
			Date: l.Line.DateOfService, POS: l.Line.PlaceOfService, Code: l.Line.Code,
			Modifiers: strings.Join(l.Line.Modifiers, " "), Label: l.Label, Pointers: pointers(l.Line.DiagPointers),
			Units: l.Line.Units, ChargeCents: l.Line.TotalCents(), PaidCents: l.PaidCents,
			ProviderName: p.Name, ProviderNPI: p.NPI, position: i,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Date != rows[j].Date {
			return rows[i].Date.Before(rows[j].Date)
		}
		return rows[i].position < rows[j].position
	})
	v := sbView{
		Clinic: c, ClientName: s.ClientName, ClientDOB: s.ClientDOB, ClientAddress: s.ClientAddress,
		PeriodFrom: s.PeriodFrom, PeriodTo: s.PeriodTo, Diagnoses: s.Diagnoses, Rows: rows,
		TotalCents: s.TotalCents(), PaidCents: s.TotalPaidCents(), BalanceCents: s.TotalCents() - s.TotalPaidCents(),
		IssuedOn: issuedOn, ID: s.ID, Note: SuperbillNote,
	}
	var buf bytes.Buffer
	if err := superbillTmpl.Execute(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
