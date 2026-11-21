// Package propapi is the property module's staff API: JSON routes under
// /v1/property/ that the core server mounts behind its own sign-in and MFA
// check (server.DataDeps.Modules), so each handler gets the caller as an
// authz.Actor. The propsvc Service decides who may do what and audits it;
// these handlers only turn HTTP into calls and errors into codes, in the
// core's style: {"error": "<code>"}.
//
// Money travels as whole cents in US dollars; dates as "YYYY-MM-DD".
// Payments here are cash or check only: no card processor is wired yet.
// Nothing here logs.
package propapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/phiguard"
)

// Route is one staff route: a net/http pattern and a handler that runs with
// the signed-in, MFA-verified caller.
type Route struct {
	Pattern string
	Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)
}

// Body limits. The core caps every module body at 64 KiB as well, so a
// document added here is at most about 47 KiB once base64 is taken off.
const (
	smallBody    = 8 << 10
	documentBody = 64 << 10
)

const dateLayout = "2006-01-02"

type api struct{ svc *propsvc.Service }

// Routes returns the staff routes over svc.
func Routes(svc *propsvc.Service) []Route {
	a := &api{svc: svc}
	return []Route{
		{"GET /v1/property/properties", a.propertiesList},
		{"POST /v1/property/properties", a.propertyCreate},
		{"GET /v1/property/properties/{id}", a.propertyGet},
		{"POST /v1/property/properties/{id}", a.propertyUpdate},
		{"POST /v1/property/properties/{id}/units", a.unitCreate},
		{"POST /v1/property/units/{id}", a.unitUpdate},
		{"GET /v1/property/units/{id}/leases", a.unitLeases},
		{"GET /v1/property/residents", a.residentsList},
		{"POST /v1/property/residents", a.residentCreate},
		{"GET /v1/property/residents/{id}", a.residentGet},
		{"POST /v1/property/residents/{id}", a.residentUpdate},
		{"GET /v1/property/leases", a.leasesList},
		{"POST /v1/property/leases", a.leaseCreate},
		{"GET /v1/property/leases/{id}", a.leaseGet},
		{"POST /v1/property/leases/{id}/activate", a.leaseActivate},
		{"POST /v1/property/leases/{id}/end", a.leaseEnd},
		{"GET /v1/property/leases/{id}/ledger", a.ledgerGet},
		{"POST /v1/property/leases/{id}/charges", a.chargeAdd},
		{"POST /v1/property/charges/{id}/void", a.chargeVoid},
		{"POST /v1/property/leases/{id}/payments", a.paymentTake},
		{"POST /v1/property/payments/{id}/refund", a.paymentRefund},
		{"GET /v1/property/requests", a.requestsList},
		{"POST /v1/property/requests", a.requestOpen},
		{"GET /v1/property/requests/{id}", a.requestGet},
		{"POST /v1/property/requests/{id}/move", a.requestMove},
		{"POST /v1/property/requests/{id}/approve", a.requestApprove},
		{"POST /v1/property/requests/{id}/decline", a.requestDecline},
		{"POST /v1/property/requests/{id}/assign", a.requestAssign},
		{"GET /v1/property/vendors", a.vendorsList},
		{"POST /v1/property/vendors", a.vendorCreate},
		{"POST /v1/property/vendors/{id}", a.vendorUpdate},
		{"GET /v1/property/vendors/{id}/members", a.vendorMembers},
		{"POST /v1/property/vendors/{id}/members", a.vendorMemberAdd},
		{"POST /v1/property/members/{id}/remove", a.vendorMemberRemove},
		{"GET /v1/property/jobs", a.jobsList},
		{"GET /v1/property/jobs/{id}", a.jobGet},
		{"POST /v1/property/jobs/{id}/move", a.jobMove},
		{"GET /v1/property/requests/{id}/media", a.mediaList},
		{"POST /v1/property/requests/{id}/media", a.mediaStart},
		{"GET /v1/property/jobs/{id}/media", a.mediaList},
		{"POST /v1/property/jobs/{id}/media", a.mediaStart},
		{"GET /v1/property/documents", a.documentsList},
		{"POST /v1/property/documents", a.documentAdd},
		{"GET /v1/property/documents/{id}", a.documentGet},
		{"POST /v1/property/documents/uploads", a.documentStart},
		{"GET /v1/property/arrears", a.arrearsList},
		{"POST /v1/property/leases/{id}/write-off", a.leaseWriteOff},
		{"GET /v1/property/leases/{id}/deposit", a.depositGet},
		{"POST /v1/property/leases/{id}/deposit/items", a.depositItemAdd},
		{"POST /v1/property/deposit-items/{id}/void", a.depositItemVoid},
		{"POST /v1/property/leases/{id}/deposit/settle", a.depositSettle},
		{"POST /v1/property/leases/{id}/deposit/refund", a.depositRefund},
	}
}

// --- plumbing, in the portal API's style.

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code phiguard.Code) {
	writeJSON(w, status, map[string]string{"error": string(code)})
}

// writeServiceError turns a Service error into a status and its code.
func writeServiceError(w http.ResponseWriter, err error) {
	code := phiguard.ClientOf(err).Code
	status := http.StatusInternalServerError
	switch code {
	case phiguard.ErrNotFound:
		status = http.StatusNotFound
	case phiguard.ErrForbidden:
		status = http.StatusForbidden
	case phiguard.ErrInvalid:
		status = http.StatusBadRequest
	case phiguard.ErrUnauthenticated:
		status = http.StatusUnauthorized
	}
	writeError(w, status, code)
}

func badRequest(w http.ResponseWriter) { writeError(w, http.StatusBadRequest, phiguard.ErrInvalid) }

// pathID returns the {id} path value when it is a uuid.
func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return "", false
	}
	return id, true
}

// readJSON decodes a JSON body of at most limit bytes with no unknown
// fields and nothing after it.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		badRequest(w)
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		badRequest(w)
		return false
	}
	return true
}

// parseDate reads a "YYYY-MM-DD" date as midnight UTC.
func parseDate(s string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, s)
	return t.UTC(), err == nil
}

func formatDate(t time.Time) string { return t.UTC().Format(dateLayout) }

func formatDatePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return formatDate(*t)
}

// --- properties and units.

// PropertyJSON is a property on the wire.
type PropertyJSON struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Street     string    `json:"street"`
	City       string    `json:"city"`
	Region     string    `json:"region"`
	PostalCode string    `json:"postal_code"`
	Kind       string    `json:"kind"`
	Archived   bool      `json:"archived"`
	CreatedAt  time.Time `json:"created_at"`
}

func propertyJSON(p property.Property) PropertyJSON {
	return PropertyJSON{ID: p.ID, Name: p.Name, Street: p.Street, City: p.City, Region: p.Region,
		PostalCode: p.PostalCode, Kind: string(p.Kind), Archived: p.Archived, CreatedAt: p.CreatedAt}
}

// UnitJSON is a unit on the wire.
type UnitJSON struct {
	ID              string    `json:"id"`
	PropertyID      string    `json:"property_id"`
	Label           string    `json:"label"`
	Bedrooms        int       `json:"bedrooms"`
	Bathrooms       int       `json:"bathrooms"`
	HalfBaths       int       `json:"half_baths"`
	SquareFeet      int       `json:"square_feet"`
	MarketRentCents int64     `json:"market_rent_cents"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
}

func unitJSON(u property.Unit) UnitJSON {
	return UnitJSON{ID: u.ID, PropertyID: u.PropertyID, Label: u.Label, Bedrooms: u.Bedrooms, Bathrooms: u.Bathrooms,
		HalfBaths: u.HalfBaths, SquareFeet: u.SquareFeet, MarketRentCents: u.MarketRent.Cents, Status: string(u.Status),
		CreatedAt: u.CreatedAt}
}

type propertyBody struct {
	Name       string `json:"name"`
	Street     string `json:"street"`
	City       string `json:"city"`
	Region     string `json:"region"`
	PostalCode string `json:"postal_code"`
	Kind       string `json:"kind"`
	Archived   bool   `json:"archived"`
}

func (b propertyBody) input() propsvc.PropertyInput {
	return propsvc.PropertyInput{Name: b.Name, Street: b.Street, City: b.City, Region: b.Region,
		PostalCode: b.PostalCode, Kind: property.Kind(b.Kind), Archived: b.Archived}
}

func (a *api) propertiesList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.ListProperties(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]PropertyJSON, 0, len(list))
	for _, p := range list {
		out = append(out, propertyJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) propertyCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in propertyBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if in.Archived {
		badRequest(w)
		return
	}
	p, err := a.svc.CreateProperty(r.Context(), actor, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, propertyJSON(p))
}

// PropertyWithUnits is a property and its units.
type PropertyWithUnits struct {
	Property PropertyJSON `json:"property"`
	Units    []UnitJSON   `json:"units"`
}

func (a *api) propertyGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, units, err := a.svc.GetProperty(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := PropertyWithUnits{Property: propertyJSON(p), Units: make([]UnitJSON, 0, len(units))}
	for _, u := range units {
		out.Units = append(out.Units, unitJSON(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) propertyUpdate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in propertyBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	p, err := a.svc.UpdateProperty(r.Context(), actor, id, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, propertyJSON(p))
}

type unitBody struct {
	Label           string `json:"label"`
	Bedrooms        int    `json:"bedrooms"`
	Bathrooms       int    `json:"bathrooms"`
	HalfBaths       int    `json:"half_baths"`
	SquareFeet      int    `json:"square_feet"`
	MarketRentCents int64  `json:"market_rent_cents"`
	Status          string `json:"status"`
}

func (b unitBody) input() propsvc.UnitInput {
	return propsvc.UnitInput{Label: b.Label, Bedrooms: b.Bedrooms, Bathrooms: b.Bathrooms, HalfBaths: b.HalfBaths,
		SquareFeet: b.SquareFeet, MarketRent: payments.Dollars(b.MarketRentCents), Status: property.UnitStatus(b.Status)}
}

func (a *api) unitCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	propertyID, ok := pathID(w, r)
	if !ok {
		return
	}
	var in unitBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	u, err := a.svc.CreateUnit(r.Context(), actor, propertyID, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, unitJSON(u))
}

func (a *api) unitUpdate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in unitBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	u, err := a.svc.UpdateUnit(r.Context(), actor, id, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, unitJSON(u))
}

// --- residents.

// ResidentJSON is a resident on the wire. Contact details are P1: never
// log them.
type ResidentJSON struct {
	ID        string    `json:"id"`
	FirstName string    `json:"first_name"`
	LastName  string    `json:"last_name"`
	Email     string    `json:"email"`
	Phone     string    `json:"phone"`
	EmailOK   bool      `json:"email_ok"`
	SMSOK     bool      `json:"sms_ok"`
	Archived  bool      `json:"archived"`
	Erased    bool      `json:"erased"`
	CreatedAt time.Time `json:"created_at"`
}

func residentJSON(p property.Resident) ResidentJSON {
	return ResidentJSON{ID: p.ID, FirstName: p.FirstName, LastName: p.LastName, Email: p.Email, Phone: p.Phone,
		EmailOK: p.EmailOK, SMSOK: p.SMSOK, Archived: p.Archived, Erased: p.ErasedAt != nil, CreatedAt: p.CreatedAt}
}

type residentBody struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	EmailOK   bool   `json:"email_ok"`
	SMSOK     bool   `json:"sms_ok"`
	Archived  bool   `json:"archived"`
}

func (b residentBody) input() propsvc.ResidentInput {
	return propsvc.ResidentInput{FirstName: b.FirstName, LastName: b.LastName, Email: b.Email, Phone: b.Phone,
		EmailOK: b.EmailOK, SMSOK: b.SMSOK, Archived: b.Archived}
}

func (a *api) residentsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.ListResidents(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]ResidentJSON, 0, len(list))
	for _, p := range list {
		out = append(out, residentJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) residentCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in residentBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if in.Archived {
		badRequest(w)
		return
	}
	p, err := a.svc.CreateResident(r.Context(), actor, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, residentJSON(p))
}

func (a *api) residentGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := a.svc.GetResident(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, residentJSON(p))
}

func (a *api) residentUpdate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in residentBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	p, err := a.svc.UpdateResident(r.Context(), actor, id, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, residentJSON(p))
}

// --- leases.

// LeaseJSON is a lease on the wire.
type LeaseJSON struct {
	ID           string    `json:"id"`
	UnitID       string    `json:"unit_id"`
	ResidentIDs  []string  `json:"resident_ids"`
	Start        string    `json:"start"`
	End          string    `json:"end,omitempty"`
	RentCents    int64     `json:"rent_cents"`
	DepositCents int64     `json:"deposit_cents"`
	DueDay       int       `json:"due_day"`
	Status       string    `json:"status"`
	EndedOn      string    `json:"ended_on,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func leaseJSON(l property.Lease) LeaseJSON {
	res := append([]string{}, l.ResidentIDs...)
	return LeaseJSON{ID: l.ID, UnitID: l.UnitID, ResidentIDs: res, Start: formatDate(l.Start), End: formatDatePtr(l.End),
		RentCents: l.Rent.Cents, DepositCents: l.Deposit.Cents, DueDay: l.DueDay, Status: string(l.Status),
		EndedOn: formatDatePtr(l.EndedOn), CreatedAt: l.CreatedAt}
}

func writeLeases(w http.ResponseWriter, list []property.Lease) {
	out := make([]LeaseJSON, 0, len(list))
	for _, l := range list {
		out = append(out, leaseJSON(l))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) leasesList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.ListLeases(r.Context(), actor, "")
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeLeases(w, list)
}

func (a *api) unitLeases(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	unitID, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := a.svc.ListLeases(r.Context(), actor, unitID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeLeases(w, list)
}

type leaseBody struct {
	UnitID       string   `json:"unit_id"`
	ResidentIDs  []string `json:"resident_ids"`
	Start        string   `json:"start"`
	End          string   `json:"end"`
	RentCents    int64    `json:"rent_cents"`
	DepositCents int64    `json:"deposit_cents"`
	DueDay       int      `json:"due_day"`
}

func (a *api) leaseCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in leaseBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	start, ok := parseDate(in.Start)
	if !ok {
		badRequest(w)
		return
	}
	var end *time.Time
	if in.End != "" {
		e, ok := parseDate(in.End)
		if !ok {
			badRequest(w)
			return
		}
		end = &e
	}
	l, err := a.svc.CreateLease(r.Context(), actor, propsvc.LeaseInput{UnitID: in.UnitID, ResidentIDs: in.ResidentIDs,
		Start: start, End: end, Rent: payments.Dollars(in.RentCents), Deposit: payments.Dollars(in.DepositCents), DueDay: in.DueDay})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, leaseJSON(l))
}

func (a *api) leaseGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	l, err := a.svc.GetLease(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, leaseJSON(l))
}

func (a *api) leaseActivate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct{}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	l, err := a.svc.ActivateLease(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, leaseJSON(l))
}

func (a *api) leaseEnd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		On string `json:"on"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	on, ok := parseDate(in.On)
	if !ok {
		badRequest(w)
		return
	}
	l, err := a.svc.EndLease(r.Context(), actor, id, on)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, leaseJSON(l))
}

// --- the ledger.

// ChargeJSON is a charge on the wire.
type ChargeJSON struct {
	ID          string    `json:"id"`
	LeaseID     string    `json:"lease_id"`
	Kind        string    `json:"kind"`
	Period      string    `json:"period,omitempty"`
	AmountCents int64     `json:"amount_cents"`
	DueOn       string    `json:"due_on"`
	Voided      bool      `json:"voided"`
	CreatedAt   time.Time `json:"created_at"`
}

func chargeJSON(c property.Charge) ChargeJSON {
	return ChargeJSON{ID: c.ID, LeaseID: c.LeaseID, Kind: string(c.Kind), Period: c.Period, AmountCents: c.Amount.Cents,
		DueOn: formatDate(c.DueOn), Voided: c.Voided, CreatedAt: c.CreatedAt}
}

// PaymentJSON is a payment on the wire. It never carries a processor token.
type PaymentJSON struct {
	ID            string    `json:"id"`
	LeaseID       string    `json:"lease_id"`
	ResidentID    string    `json:"resident_id,omitempty"`
	AmountCents   int64     `json:"amount_cents"`
	Method        string    `json:"method"`
	Status        string    `json:"status"`
	RefundedCents int64     `json:"refunded_cents"`
	CreatedAt     time.Time `json:"created_at"`
}

func paymentJSON(p property.Payment) PaymentJSON {
	return PaymentJSON{ID: p.ID, LeaseID: p.LeaseID, ResidentID: p.ResidentID, AmountCents: p.Amount.Cents,
		Method: string(p.Method), Status: string(p.Status), RefundedCents: p.Refunded.Cents, CreatedAt: p.CreatedAt}
}

// LedgerJSON is a lease's charges, payments and balance owed.
type LedgerJSON struct {
	Charges      []ChargeJSON  `json:"charges"`
	Payments     []PaymentJSON `json:"payments"`
	BalanceCents int64         `json:"balance_cents"`
}

func (a *api) ledgerGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	led, err := a.svc.LeaseLedger(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := LedgerJSON{Charges: make([]ChargeJSON, 0, len(led.Charges)), Payments: make([]PaymentJSON, 0, len(led.Payments)),
		BalanceCents: led.Balance.Cents}
	for _, c := range led.Charges {
		out.Charges = append(out.Charges, chargeJSON(c))
	}
	for _, p := range led.Payments {
		out.Payments = append(out.Payments, paymentJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) chargeAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	leaseID, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind        string `json:"kind"`
		AmountCents int64  `json:"amount_cents"`
		DueOn       string `json:"due_on"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	due, ok := parseDate(in.DueOn)
	if !ok {
		badRequest(w)
		return
	}
	c, err := a.svc.AddCharge(r.Context(), actor, leaseID, property.ChargeKind(in.Kind), payments.Dollars(in.AmountCents), due)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, chargeJSON(c))
}

func (a *api) chargeVoid(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct{}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if err := a.svc.VoidCharge(r.Context(), actor, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) paymentTake(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	leaseID, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		ResidentID  string `json:"resident_id"`
		AmountCents int64  `json:"amount_cents"`
		Method      string `json:"method"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	m := payments.Method(in.Method)
	if m != payments.Cash && m != payments.Check {
		badRequest(w)
		return
	}
	p, err := a.svc.TakePayment(r.Context(), actor, propsvc.PaymentInput{LeaseID: leaseID, ResidentID: in.ResidentID,
		Amount: payments.Dollars(in.AmountCents), Method: m})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, paymentJSON(p))
}

func (a *api) paymentRefund(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	p, err := a.svc.Refund(r.Context(), actor, id, payments.Dollars(in.AmountCents))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, paymentJSON(p))
}

// --- maintenance requests.

// RequestJSON is a maintenance request on the wire.
type RequestJSON struct {
	ID               string    `json:"id"`
	UnitID           string    `json:"unit_id"`
	ResidentID       string    `json:"resident_id,omitempty"`
	Category         string    `json:"category"`
	Priority         string    `json:"priority"`
	Summary          string    `json:"summary"`
	Details          string    `json:"details"`
	Status           string    `json:"status"`
	ScheduledFor     string    `json:"scheduled_for,omitempty"`
	ClosedAt         string    `json:"closed_at,omitempty"`
	Emergency        bool      `json:"emergency"`
	AssigneeUserID   string    `json:"assignee_user_id,omitempty"`
	AssigneeVendorID string    `json:"assignee_vendor_id,omitempty"`
	DeclineReason    string    `json:"decline_reason,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func requestJSON(q property.Request) RequestJSON {
	return RequestJSON{ID: q.ID, UnitID: q.UnitID, ResidentID: q.ResidentID, Category: string(q.Category),
		Priority: string(q.Priority), Summary: q.Summary, Details: q.Details, Status: string(q.Status),
		ScheduledFor: formatDatePtr(q.ScheduledFor), ClosedAt: formatDatePtr(q.ClosedAt), Emergency: q.Emergency,
		AssigneeUserID: q.AssigneeUserID, AssigneeVendorID: q.AssigneeVendorID, DeclineReason: q.DeclineReason,
		CreatedAt: q.CreatedAt, UpdatedAt: q.UpdatedAt}
}

func (a *api) requestsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	openOnly := false
	switch r.URL.Query().Get("open") {
	case "":
	case "1":
		openOnly = true
	default:
		badRequest(w)
		return
	}
	list, err := a.svc.ListRequests(r.Context(), actor, openOnly)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]RequestJSON, 0, len(list))
	for _, q := range list {
		out = append(out, requestJSON(q))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) requestOpen(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in struct {
		UnitID     string `json:"unit_id"`
		ResidentID string `json:"resident_id"`
		Category   string `json:"category"`
		Priority   string `json:"priority"`
		Summary    string `json:"summary"`
		Details    string `json:"details"`
		Emergency  bool   `json:"emergency"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	q, err := a.svc.OpenRequest(r.Context(), actor, propsvc.RequestInput{UnitID: in.UnitID, ResidentID: in.ResidentID,
		Category: property.Category(in.Category), Priority: property.Priority(in.Priority), Summary: in.Summary, Details: in.Details,
		Emergency: in.Emergency})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, requestJSON(q))
}

func (a *api) requestGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	q, err := a.svc.GetRequest(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requestJSON(q))
}

func (a *api) requestMove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		To           string  `json:"to"`
		ScheduledFor string  `json:"scheduled_for"`
		Priority     string  `json:"priority"`
		Details      *string `json:"details"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	mv := propsvc.RequestMove{To: property.RequestStatus(in.To), Priority: property.Priority(in.Priority), Details: in.Details}
	if in.ScheduledFor != "" {
		on, ok := parseDate(in.ScheduledFor)
		if !ok {
			badRequest(w)
			return
		}
		mv.ScheduledFor = on
	}
	q, err := a.svc.MoveRequest(r.Context(), actor, id, mv)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requestJSON(q))
}

type assigneeBody struct {
	UserID   string `json:"user_id"`
	VendorID string `json:"vendor_id"`
}

func (a *api) requestApprove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	a.assignLike(w, r, actor, a.svc.ApproveRequest)
}

func (a *api) requestAssign(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	a.assignLike(w, r, actor, a.svc.AssignRequest)
}

func (a *api) assignLike(w http.ResponseWriter, r *http.Request, actor authz.Actor,
	call func(context.Context, authz.Actor, string, propsvc.Assignee) (property.Request, error)) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in assigneeBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	q, err := call(r.Context(), actor, id, propsvc.Assignee{UserID: in.UserID, VendorID: in.VendorID})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requestJSON(q))
}

func (a *api) requestDecline(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	q, err := a.svc.DeclineRequest(r.Context(), actor, id, in.Reason)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requestJSON(q))
}

// --- approved vendors.

// VendorJSON is a vendor on the wire.
type VendorJSON struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Trade     string    `json:"trade"`
	Phone     string    `json:"phone"`
	Email     string    `json:"email"`
	Archived  bool      `json:"archived"`
	CreatedAt time.Time `json:"created_at"`
}

func vendorJSON(v property.Vendor) VendorJSON {
	return VendorJSON{ID: v.ID, Name: v.Name, Trade: string(v.Trade), Phone: v.Phone, Email: v.Email, Archived: v.Archived, CreatedAt: v.CreatedAt}
}

type vendorBody struct {
	Name     string `json:"name"`
	Trade    string `json:"trade"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Archived bool   `json:"archived"`
}

func (b vendorBody) input() propsvc.VendorInput {
	return propsvc.VendorInput{Name: b.Name, Trade: property.Category(b.Trade), Phone: b.Phone, Email: b.Email, Archived: b.Archived}
}

func (a *api) vendorsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	list, err := a.svc.ListVendors(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]VendorJSON, 0, len(list))
	for _, v := range list {
		out = append(out, vendorJSON(v))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) vendorCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in vendorBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if in.Archived {
		badRequest(w)
		return
	}
	v, err := a.svc.CreateVendor(r.Context(), actor, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, vendorJSON(v))
}

func (a *api) vendorUpdate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in vendorBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	v, err := a.svc.UpdateVendor(r.Context(), actor, id, in.input())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vendorJSON(v))
}

// --- documents.

// DocumentJSON is a document's details on the wire, without its content.
type DocumentJSON struct {
	ID          string    `json:"id"`
	OwnerType   string    `json:"owner_type"`
	OwnerID     string    `json:"owner_id"`
	Title       string    `json:"title"`
	Kind        string    `json:"kind"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	Erased      bool      `json:"erased"`
	CreatedAt   time.Time `json:"created_at"`
	// UploadID is set on a document sent over the upload path: its bytes
	// are read from /v1/uploads/{upload_id}, not with it.
	UploadID string `json:"upload_id,omitempty"`
}

func documentJSON(d property.Document) DocumentJSON {
	return DocumentJSON{ID: d.ID, OwnerType: string(d.OwnerType), OwnerID: d.OwnerID, Title: d.Title, Kind: string(d.Kind),
		ContentType: d.ContentType, Size: d.Size, Erased: d.ErasedAt != nil, CreatedAt: d.CreatedAt, UploadID: d.UploadID}
}

func (a *api) documentsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	q := r.URL.Query()
	list, err := a.svc.ListDocuments(r.Context(), actor, property.OwnerType(q.Get("owner_type")), q.Get("owner_id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]DocumentJSON, 0, len(list))
	for _, d := range list {
		out = append(out, documentJSON(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) documentAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in struct {
		OwnerType   string `json:"owner_type"`
		OwnerID     string `json:"owner_id"`
		Title       string `json:"title"`
		Kind        string `json:"kind"`
		ContentType string `json:"content_type"`
		Content     string `json:"content"` // base64
	}
	if !readJSON(w, r, documentBody, &in) {
		return
	}
	content, err := base64.StdEncoding.DecodeString(in.Content)
	if err != nil || len(content) == 0 {
		badRequest(w)
		return
	}
	d, err := a.svc.AddDocument(r.Context(), actor, propsvc.DocumentInput{OwnerType: property.OwnerType(in.OwnerType),
		OwnerID: in.OwnerID, Title: in.Title, Kind: property.DocKind(in.Kind), ContentType: in.ContentType, Content: content})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, documentJSON(d))
}

// DocumentWithContent is a document and its content, base64.
type DocumentWithContent struct {
	DocumentJSON
	Content string `json:"content"`
}

func (a *api) documentGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	d, content, err := a.svc.GetDocument(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, DocumentWithContent{DocumentJSON: documentJSON(d), Content: base64.StdEncoding.EncodeToString(content)})
}
