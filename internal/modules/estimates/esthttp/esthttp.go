// Package esthttp is the Estimates module's HTTP routes: the fee schedule,
// billing details, self-pay flags, Good Faith Estimates, superbills and the
// "estimate due" list. The core mounts them with Mount, passing its own
// session check (a verified, enabled caller after MFA); each service decides
// who may do what and audits it. Errors reach the client as a code and,
// for a rule the person can fix, a fixed reason key; never a value.
package esthttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/due"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/modules/estimates/gfesvc"
	"newmill-platform/internal/modules/estimates/sbsvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// bodyBytes is the largest request body these routes read.
const bodyBytes = 65536

// DueWindow is how far ahead the "estimate due" list looks.
const DueWindow = 31 * 24 * time.Hour

// Bookings lists the booked and confirmed appointments the actor may see
// that start in [from, to), as due.Bookings in the clinic's time zone.
type Bookings interface {
	Bookings(ctx context.Context, a authz.Actor, from, to time.Time) ([]due.Booking, error)
}

// Coverage is the Claims module's one answer to this module: whether
// claims will be filed for a client. Its refusal is an error, never false.
type Coverage interface {
	ClaimsWillBeFiled(ctx context.Context, tenantID string, a authz.Actor, clientID string) (bool, error)
}

// Deps are the services behind the routes. Loc is the clinic's time zone
// (UTC when nil); Clock defaults to time.Now.
type Deps struct {
	Fees       *feesvc.Service
	GFEs       *gfesvc.Service
	Superbills *sbsvc.Service
	Settings   *settings.Settings
	Bookings   Bookings
	// Coverage, when the build has the Claims module, says whether claims
	// will be filed for a client; nil means no one files claims here.
	Coverage Coverage
	Loc      *time.Location
	Clock    func() time.Time
}

// ActorHandler is a handler that runs with the caller's actor.
type ActorHandler = func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// With wraps an ActorHandler in the core's session check.
type With func(ActorHandler) http.HandlerFunc

// Mount adds the routes to mux. Nothing is mounted when a service is
// missing.
func (d *Deps) Mount(mux *http.ServeMux, with With) {
	if with == nil {
		return
	}
	for _, rt := range d.Routes() {
		mux.HandleFunc(rt.Pattern, with(rt.Handler))
	}
}

// Routes are the estimates routes, for a build that plugs them in as a
// module (plan v2, 2026-11-22). Nothing is returned when a service is
// missing.
func (d *Deps) Routes() []apihttp.Route {
	if d == nil || d.Fees == nil || d.GFEs == nil || d.Superbills == nil || d.Settings == nil {
		return nil
	}
	out := []apihttp.Route{
		{Pattern: "GET /v1/estimates/fees", Handler: d.feesList},
		{Pattern: "POST /v1/estimates/fees", Handler: d.feePut},
		{Pattern: "GET /v1/estimates/billing-identity", Handler: d.identityGet},
		{Pattern: "POST /v1/estimates/billing-identity", Handler: d.identityPut},
		{Pattern: "GET /v1/estimates/clinicians/{id}/billing", Handler: d.clinicianGet},
		{Pattern: "POST /v1/estimates/clinicians/{id}/billing", Handler: d.clinicianPut},
		{Pattern: "GET /v1/customers/{id}/self-pay", Handler: d.selfPayGet},
		{Pattern: "POST /v1/customers/{id}/self-pay", Handler: d.selfPayPut},
		{Pattern: "GET /v1/customers/{id}/estimates", Handler: d.gfeList},
		{Pattern: "POST /v1/customers/{id}/estimates", Handler: d.gfeIssue},
		{Pattern: "GET /v1/estimates/{id}", Handler: d.gfeGet},
		{Pattern: "GET /v1/estimates/{id}/page", Handler: d.gfePage},
		{Pattern: "GET /v1/customers/{id}/superbills", Handler: d.sbList},
		{Pattern: "POST /v1/customers/{id}/superbills", Handler: d.sbIssue},
		{Pattern: "GET /v1/superbills/{id}", Handler: d.sbGet},
		{Pattern: "GET /v1/superbills/{id}/page", Handler: d.sbPage},
	}
	if d.Bookings != nil {
		out = append(out, apihttp.Route{Pattern: "GET /v1/estimates/due", Handler: d.dueList})
	}
	return out
}

func (d *Deps) now() time.Time {
	if d.Clock != nil {
		return d.Clock()
	}
	return time.Now()
}

func (d *Deps) loc() *time.Location {
	if d.Loc == nil {
		return time.UTC
	}
	return d.Loc
}

// --- plumbing.

type errorJSON struct {
	Error  phiguard.Code `json:"error"`
	Reason string        `json:"reason,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// reasons are the rules a person can fix, by fixed key. The key names the
// rule, never a value.
var reasons = []struct {
	err error
	key string
}{
	{estimates.ErrClientRef, "client"}, {estimates.ErrClientName, "client_name"}, {estimates.ErrClientDOB, "client_dob"},
	{estimates.ErrClientAddress, "client_address"}, {estimates.ErrPrimaryService, "primary_service"},
	{estimates.ErrLineCount, "line_count"}, {estimates.ErrLabel, "label"}, {estimates.ErrDiagnoses, "diagnoses"},
	{estimates.ErrRecurring, "recurring"}, {estimates.ErrPeriod, "period"}, {estimates.ErrPaid, "paid"},
	{estimates.ErrClinician, "clinician"}, {estimates.ErrNPI, "npi"}, {estimates.ErrTIN, "tin"},
	{estimates.ErrState, "state"}, {estimates.ErrPostal, "postal"}, {estimates.ErrPOS, "place_of_service"},
	{estimates.ErrTaxonomy, "taxonomy"}, {estimates.ErrPrice, "price"}, {estimates.ErrUnits, "units"},
	{estimates.ErrCode, "code"}, {estimates.ErrAppointment, "appointment_type"}, {estimates.ErrRequired, "required"},
	{estapi.ErrLineDate, "date_of_service"}, {estapi.ErrLineCode, "code"}, {estapi.ErrLineModifiers, "modifiers"},
	{estapi.ErrLineUnits, "units"}, {estapi.ErrLineCharge, "charge"}, {estapi.ErrLinePOS, "place_of_service"},
	{estapi.ErrLinePointers, "diag_pointers"}, {estapi.ErrLineNPI, "npi"}, {estapi.ErrDiagnosisCount, "diagnoses"},
	{feesvc.ErrDuplicateActive, "duplicate_active"}, {gfesvc.ErrDelivery, "delivery"},
	{gfesvc.ErrNoBillingIdentity, "billing_identity_missing"}, {gfesvc.ErrNoClinicianBilling, "clinician_billing_missing"},
	{gfesvc.ErrNotSupersedable, "not_supersedable"}, {sbsvc.ErrNoBillingIdentity, "billing_identity_missing"},
	{sbsvc.ErrNoClinicianBilling, "clinician_billing_missing"},
}

// writeErr turns a service error into a status, a code and maybe a reason.
func writeErr(w http.ResponseWriter, err error) {
	for _, r := range reasons {
		if errors.Is(err, r.err) {
			status := http.StatusBadRequest
			if r.key == "duplicate_active" || r.key == "not_supersedable" {
				status = http.StatusConflict
			}
			writeJSON(w, status, errorJSON{Error: phiguard.ErrInvalid, Reason: r.key})
			return
		}
	}
	code := phiguard.ClientOf(err).Code
	status := http.StatusInternalServerError
	switch code {
	case phiguard.ErrNotFound:
		status = http.StatusNotFound
	case phiguard.ErrForbidden:
		status = http.StatusForbidden
	case phiguard.ErrInvalid:
		status = http.StatusBadRequest
	}
	writeJSON(w, status, errorJSON{Error: code})
}

func invalid(w http.ResponseWriter, reason string) {
	writeJSON(w, http.StatusBadRequest, errorJSON{Error: phiguard.ErrInvalid, Reason: reason})
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		invalid(w, "body")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, errorJSON{Error: phiguard.ErrNotFound})
		return "", false
	}
	return id, true
}

// writePage serves an issued page: self-contained HTML with its own styles
// and nothing else, so the policy allows inline styles only.
func writePage(w http.ResponseWriter, page []byte) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page)
}

func parseOptDate(s string) (*estapi.Date, bool) {
	if s == "" {
		return nil, true
	}
	d, err := estapi.ParseDate(s)
	if err != nil {
		return nil, false
	}
	return &d, true
}

// --- fee schedule and billing.

func (d *Deps) feesList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := d.Fees.ListFees(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]feeJSON, 0, len(list))
	for _, f := range list {
		out = append(out, feeOut(f))
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Deps) feePut(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in feeJSON
	if !decode(w, r, &in) {
		return
	}
	f, err := d.Fees.PutFee(r.Context(), a, in.in())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, feeOut(f))
}

func (d *Deps) identityGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	b, ok, err := d.Fees.GetIdentity(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"set": false})
		return
	}
	// The TIN is shown masked; only its last four digits leave the server.
	tin := ""
	if len(b.TIN) == 9 {
		tin = "*****" + b.TIN[5:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"set": true, "identity": identityJSON{LegalName: b.LegalName, NPI: b.NPI,
		TIN: tin, AddressLine1: b.AddressLine1, AddressLine2: b.AddressLine2, City: b.City, State: b.State,
		Postal: b.Postal, Phone: b.Phone, DefaultPOS: b.DefaultPOS}})
}

func (d *Deps) identityPut(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in identityJSON
	if !decode(w, r, &in) {
		return
	}
	// The page only ever holds the masked TIN; sending it back (or nothing)
	// keeps the one on file.
	if in.TIN == "" || strings.HasPrefix(in.TIN, "*") {
		cur, ok, err := d.Fees.GetIdentity(r.Context(), a)
		if err != nil {
			writeErr(w, err)
			return
		}
		if !ok {
			invalid(w, "tin")
			return
		}
		in.TIN = cur.TIN
	}
	err := d.Fees.PutIdentity(r.Context(), a, estimates.BillingIdentity{LegalName: in.LegalName, NPI: in.NPI, TIN: in.TIN,
		AddressLine1: in.AddressLine1, AddressLine2: in.AddressLine2, City: in.City, State: in.State, Postal: in.Postal,
		Phone: in.Phone, DefaultPOS: in.DefaultPOS})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Deps) clinicianGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, set, err := d.Fees.GetClinician(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"set": set, "billing": clinicianJSON{UserID: id, NPI: c.NPI,
		LicenceType: c.LicenceType, LicenceState: c.LicenceState, Taxonomy: c.Taxonomy}})
}

func (d *Deps) clinicianPut(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in clinicianJSON
	if !decode(w, r, &in) {
		return
	}
	err := d.Fees.PutClinician(r.Context(), a, estimates.ClinicianBilling{UserID: id, NPI: in.NPI,
		LicenceType: in.LicenceType, LicenceState: in.LicenceState, Taxonomy: in.Taxonomy})
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Deps) selfPayGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, set, filed, err := d.selfPay(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, selfPayJSON{SelfPay: v, Set: set, ClaimsFiled: filed})
}

// selfPay says whether a client needs a Good Faith Estimate as self-pay
// (45 CFR 149.610: uninsured, or insured but not filing a claim). What
// staff saved wins. Unset, a client the Claims module will file claims for
// is not self-pay (filed is true); otherwise, or when that answer cannot be
// had, the client counts as self-pay, so no estimate is missed.
func (d *Deps) selfPay(ctx context.Context, a authz.Actor, client string) (selfPay, set, filed bool, err error) {
	v, set, err := d.Fees.GetSelfPay(ctx, a, client)
	if err != nil {
		return false, false, false, err
	}
	if set {
		return v, true, false, nil
	}
	if d.Coverage != nil {
		if will, err := d.Coverage.ClaimsWillBeFiled(ctx, a.TenantID, a, client); err == nil && will {
			return false, false, true, nil
		}
	}
	return true, false, false, nil
}

func (d *Deps) selfPayPut(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in selfPayJSON
	if !decode(w, r, &in) {
		return
	}
	if err := d.Fees.PutSelfPay(r.Context(), a, id, in.SelfPay); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Good Faith Estimates.

func (d *Deps) gfeList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := d.GFEs.ListForClient(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]gfeJSON, 0, len(list))
	for _, g := range list {
		out = append(out, gfeOut(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Deps) gfeIssue(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	client, ok := pathID(w, r)
	if !ok {
		return
	}
	var in gfeIssueJSON
	if !decode(w, r, &in) {
		return
	}
	sched, ok1 := parseOptDate(in.ScheduledOn)
	dueBy, ok2 := parseOptDate(in.DueBy)
	if !ok1 || !ok2 {
		invalid(w, "date")
		return
	}
	issue := gfesvc.IssueInput{ClientRef: client, PrimaryService: in.PrimaryService, ScheduledOn: sched,
		Diagnoses: in.Diagnoses, DueBy: dueBy, Delivery: in.Delivery, SupersedesID: in.SupersedesID}
	if s := in.Recurring; s != nil {
		from, e1 := estapi.ParseDate(s.From)
		to, e2 := estapi.ParseDate(s.To)
		if e1 != nil || e2 != nil {
			invalid(w, "recurring")
			return
		}
		issue.Recurring = &estimates.RecurringScope{Every: s.Every, Count: s.Count, From: from, To: to}
	}
	for _, l := range in.Lines {
		line, ok := l.service()
		if !ok {
			invalid(w, "date_of_service")
			return
		}
		issue.Lines = append(issue.Lines, estimates.GFELine{RenderingClinicianID: l.RenderingClinicianID, Line: line, Label: l.Label})
	}
	g, _, err := d.GFEs.Issue(r.Context(), a, issue)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, gfeOut(g))
}

func (d *Deps) gfeGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	g, err := d.GFEs.Get(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, gfeOut(g))
}

func (d *Deps) gfePage(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	page, err := d.GFEs.Page(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writePage(w, page)
}

// --- superbills.

func (d *Deps) sbList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := d.Superbills.ListForClient(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]sbJSON, 0, len(list))
	for _, s := range list {
		out = append(out, sbOut(s))
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Deps) sbIssue(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	client, ok := pathID(w, r)
	if !ok {
		return
	}
	var in sbIssueJSON
	if !decode(w, r, &in) {
		return
	}
	from, e1 := estapi.ParseDate(in.PeriodFrom)
	to, e2 := estapi.ParseDate(in.PeriodTo)
	if e1 != nil || e2 != nil {
		invalid(w, "period")
		return
	}
	issue := sbsvc.IssueInput{ClientRef: client, PeriodFrom: from, PeriodTo: to, Diagnoses: in.Diagnoses}
	for _, l := range in.Lines {
		line, ok := l.service()
		if !ok {
			invalid(w, "date_of_service")
			return
		}
		issue.Lines = append(issue.Lines, sbsvc.InputLine{RenderingClinicianID: l.RenderingClinicianID,
			AppointmentRef: l.AppointmentRef, Line: line, Label: l.Label, PaidCents: l.PaidCents})
	}
	sb, _, err := d.Superbills.Issue(r.Context(), a, issue)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sbOut(sb))
}

func (d *Deps) sbGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	sb, err := d.Superbills.Get(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sbOut(sb))
}

func (d *Deps) sbPage(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	page, err := d.Superbills.Page(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writePage(w, page)
}

// --- the "estimate due" list.

// dueList lists, for the next DueWindow, the self-pay bookings the actor
// may see that still need an estimate. Clients the actor may not read are
// left out rather than failing the whole list.
func (d *Deps) dueList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	ctx := r.Context()
	if on, err := due.FlagOnBooking(ctx, d.Settings, a.TenantID); err != nil || !on {
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, []dueJSON{})
		return
	}
	now := d.now()
	today := estapi.DateOf(now, d.loc())
	bookings, err := d.Bookings.Bookings(ctx, a, now, now.Add(DueWindow))
	if err != nil {
		writeErr(w, err)
		return
	}
	cal, err := due.ClinicCalendar(ctx, d.Settings, a.TenantID, today.Year-1, today.Year, today.Year+1)
	if err != nil {
		writeErr(w, err)
		return
	}
	selfPay := map[string]bool{}
	issued := map[string][]estimates.GFE{}
	for _, b := range bookings {
		if _, seen := selfPay[b.ClientRef]; seen {
			continue
		}
		v, _, _, err := d.selfPay(ctx, a, b.ClientRef)
		if err != nil {
			selfPay[b.ClientRef] = false
			continue
		}
		selfPay[b.ClientRef] = v
		if v {
			list, err := d.GFEs.ListForClient(ctx, a, b.ClientRef)
			if err != nil {
				selfPay[b.ClientRef] = false
				continue
			}
			issued[b.ClientRef] = list
		}
	}
	items := due.List(cal, today, bookings, func(c string) bool { return selfPay[c] }, issued)
	out := make([]dueJSON, 0, len(items))
	for _, it := range items {
		out = append(out, dueOut(it))
	}
	writeJSON(w, http.StatusOK, out)
}
