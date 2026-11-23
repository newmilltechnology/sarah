// Package claimhttp is the Claims module's staff API: payers, client
// coverage, claims and remittances, for a caller who has passed MFA (the
// server's withActor runs before every handler).
//
// Every handler is a thin shell over claimsvc: the service makes the core
// decision, the module's permission table and the claims.enabled check, and
// audits; a handler only parses ids and JSON and writes the answer. Errors
// carry a code, never data. URLs carry ids only: a client is named by its
// record's uuid, never by anything about the person.
//
// Submit stays fail-closed while the build supplies no 837 parties: it
// answers 503 with the code claims_not_configured and sends nothing.
package claimhttp

import (
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimsvc"
	"newmill-platform/internal/phiguard"
)

// Deps are the services behind the routes.
type Deps struct {
	Claims *claimsvc.Service
	// NewID makes the id of a new payer or coverage; nil means ids.NewUUID.
	NewID func() (string, error)
}

// ClaimBodyBytes is the body limit of a claim's create and update: up to
// claims.MaxLines lines with their codes.
const ClaimBodyBytes = 64 << 10

const dateLayout = "2006-01-02"

type handlers struct{ d Deps }

// Routes are the Claims module's routes; none when the service is not set.
func Routes(d Deps) []apihttp.Route {
	if d.Claims == nil {
		return nil
	}
	if d.NewID == nil {
		d.NewID = ids.NewUUID
	}
	h := &handlers{d: d}
	return []apihttp.Route{
		{Pattern: "GET /v1/claims/payers", Handler: h.listPayers},
		{Pattern: "POST /v1/claims/payers", Handler: h.createPayer},
		{Pattern: "GET /v1/claims/clients/{id}/coverage", Handler: h.listCoverage},
		{Pattern: "POST /v1/claims/clients/{id}/coverage", Handler: h.createCoverage},
		{Pattern: "POST /v1/claims/clients/{id}/coverage/{coverage}/end", Handler: h.endCoverage},
		{Pattern: "GET /v1/claims/clients/{id}/claims", Handler: h.listClaims},
		{Pattern: "POST /v1/claims", Handler: h.createClaim, MaxBody: ClaimBodyBytes},
		{Pattern: "GET /v1/claims/{id}", Handler: h.getClaim},
		{Pattern: "PUT /v1/claims/{id}", Handler: h.updateClaim, MaxBody: ClaimBodyBytes},
		{Pattern: "POST /v1/claims/{id}/ready", Handler: h.setReady},
		{Pattern: "POST /v1/claims/submit", Handler: h.submit},
		{Pattern: "GET /v1/claims/{id}/remittances", Handler: h.listRemittances},
	}
}

// writeErr writes a service error as its status and code; claims not yet
// sendable is 503 with its own code.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, claimsvc.ErrNotConfigured) || phiguard.ClientOf(err).Code == claimsvc.CodeNotConfigured {
		apihttp.WriteError(w, http.StatusServiceUnavailable, claimsvc.CodeNotConfigured)
		return
	}
	apihttp.WriteServiceError(w, err)
}

func badRequest(w http.ResponseWriter) {
	apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
}

func parseDate(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(dateLayout, s, time.UTC)
	return t, err == nil
}

// --- payers.

type payerJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	PayerID string `json:"payer_id"`
}

type payerBody struct {
	Name    string `json:"name"`
	PayerID string `json:"payer_id"`
}

func (h *handlers) listPayers(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Claims.ListPayers(r.Context(), a.TenantID, a)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]payerJSON, 0, len(list))
	for _, p := range list {
		out = append(out, payerJSON{ID: p.ID, Name: p.Name, PayerID: p.PayerID})
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

func (h *handlers) createPayer(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body payerBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		badRequest(w)
		return
	}
	id, err := h.d.NewID()
	if err != nil {
		apihttp.WriteError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	p := claims.Payer{ID: id, TenantID: a.TenantID, Name: body.Name, PayerID: body.PayerID, Synthetic: true}
	if err := h.d.Claims.PutPayer(r.Context(), a.TenantID, a, p); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: id})
}

// --- coverage.

type coverageJSON struct {
	ID            string  `json:"id"`
	ClientID      string  `json:"client_id"`
	PayerRef      string  `json:"payer_ref"`
	MemberID      string  `json:"member_id"`
	Relationship  string  `json:"relationship"`
	Priority      string  `json:"priority"`
	EffectiveFrom string  `json:"effective_from"`
	EffectiveTo   *string `json:"effective_to"`
	// Subscriber is null when the client is the subscriber. Every field is
	// P1; this answer only reaches a caller ListCoverage's P1 decision allows.
	Subscriber *subscriberJSON `json:"subscriber"`
}

type addressJSON struct {
	Line1 string `json:"line1"`
	Line2 string `json:"line2"`
	City  string `json:"city"`
	State string `json:"state"`
	Zip   string `json:"zip"`
}

// subscriberJSON is the policy holder when the client is not. DateOfBirth is
// a YYYY-MM-DD date or null; empty optional names are "".
type subscriberJSON struct {
	Family      string      `json:"family"`
	Given       string      `json:"given"`
	Middle      string      `json:"middle"`
	Suffix      string      `json:"suffix"`
	DateOfBirth *string     `json:"date_of_birth"`
	Sex         string      `json:"sex"`
	Address     addressJSON `json:"address"`
}

func subscriberToJSON(s *claims.Subscriber) *subscriberJSON {
	if s == nil {
		return nil
	}
	out := &subscriberJSON{Family: s.Family, Given: s.Given, Middle: s.Middle, Suffix: s.Suffix, Sex: s.Sex,
		Address: addressJSON(s.Address)}
	if !s.DateOfBirth.IsZero() {
		d := s.DateOfBirth.UTC().Format(dateLayout)
		out.DateOfBirth = &d
	}
	return out
}

// subscriber turns the body's block into the model's; false on a date that
// does not parse. The service validates the rest.
func (b *subscriberJSON) subscriber() (*claims.Subscriber, bool) {
	if b == nil {
		return nil, true
	}
	s := &claims.Subscriber{Family: b.Family, Given: b.Given, Middle: b.Middle, Suffix: b.Suffix, Sex: b.Sex,
		Address: claims.Address(b.Address)}
	if b.DateOfBirth != nil {
		d, ok := parseDate(*b.DateOfBirth)
		if !ok {
			return nil, false
		}
		s.DateOfBirth = d
	}
	return s, true
}

func coverageToJSON(c claims.Coverage) coverageJSON {
	out := coverageJSON{ID: c.ID, ClientID: c.ClientRef, PayerRef: c.PayerRef, MemberID: c.MemberID,
		Relationship: string(c.Relationship), Priority: string(c.Priority), EffectiveFrom: c.EffectiveFrom.UTC().Format(dateLayout),
		Subscriber: subscriberToJSON(c.Subscriber)}
	if c.EffectiveTo != nil {
		s := c.EffectiveTo.UTC().Format(dateLayout)
		out.EffectiveTo = &s
	}
	return out
}

type coverageBody struct {
	PayerRef      string          `json:"payer_ref"`
	MemberID      string          `json:"member_id"`
	Relationship  string          `json:"relationship"`
	Priority      string          `json:"priority"`
	EffectiveFrom string          `json:"effective_from"`
	EffectiveTo   *string         `json:"effective_to"`
	Subscriber    *subscriberJSON `json:"subscriber"`
}

func (h *handlers) listCoverage(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	clientID, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.d.Claims.ListCoverage(r.Context(), a.TenantID, a, clientID)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]coverageJSON, 0, len(list))
	for _, c := range list {
		out = append(out, coverageToJSON(c))
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

func (h *handlers) createCoverage(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	clientID, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body coverageBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		badRequest(w)
		return
	}
	from, ok := parseDate(body.EffectiveFrom)
	if !ok {
		badRequest(w)
		return
	}
	var to *time.Time
	if body.EffectiveTo != nil {
		t, ok := parseDate(*body.EffectiveTo)
		if !ok {
			badRequest(w)
			return
		}
		to = &t
	}
	sub, ok := body.Subscriber.subscriber()
	if !ok {
		badRequest(w)
		return
	}
	id, err := h.d.NewID()
	if err != nil {
		apihttp.WriteError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	c := claims.Coverage{ID: id, TenantID: a.TenantID, ClientRef: clientID, PayerRef: body.PayerRef, MemberID: body.MemberID,
		Relationship: claims.Relationship(body.Relationship), Priority: claims.Priority(body.Priority),
		EffectiveFrom: from, EffectiveTo: to, Subscriber: sub, Synthetic: true}
	if err := h.d.Claims.PutCoverage(r.Context(), a.TenantID, a, c); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: id})
}

type endBody struct {
	LastDay string `json:"last_day"`
}

func (h *handlers) endCoverage(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	clientID, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	coverageID := r.PathValue("coverage")
	if !ids.IsUUID(coverageID) {
		apihttp.WriteError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	}
	var body endBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		badRequest(w)
		return
	}
	last, ok := parseDate(body.LastDay)
	if !ok {
		badRequest(w)
		return
	}
	c, err := h.d.Claims.EndCoverage(r.Context(), a.TenantID, a, clientID, coverageID, last)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, coverageToJSON(c))
}

// --- claims.

type providerJSON struct {
	NPI      string `json:"npi"`
	Taxonomy string `json:"taxonomy"`
	UserRef  string `json:"user_ref,omitempty"`
}

type lineJSON struct {
	ServiceDate    string   `json:"service_date"`
	Code           string   `json:"code"`
	Modifiers      []string `json:"modifiers"`
	Units          int      `json:"units"`
	ChargeCents    int64    `json:"charge_cents"`
	PlaceOfService string   `json:"place_of_service"`
	DiagPointers   []int    `json:"diag_pointers"`
}

type claimJSON struct {
	ID           string       `json:"id"`
	ClientID     string       `json:"client_id"`
	Rendering    providerJSON `json:"rendering"`
	Billing      providerJSON `json:"billing"`
	PayerRef     string       `json:"payer_ref"`
	PayerID      string       `json:"payer_id"`
	MemberID     string       `json:"member_id"`
	Relationship string       `json:"relationship"`
	Diagnoses    []string     `json:"diagnoses"`
	Lines        []lineJSON   `json:"lines"`
	Frequency    string       `json:"frequency"`
	OriginalRef  string       `json:"original_ref,omitempty"`
	Status       string       `json:"status"`
	TotalCents   int64        `json:"total_cents"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

func claimToJSON(c claims.Claim) claimJSON {
	out := claimJSON{ID: c.ID, ClientID: c.ClientRef,
		Rendering: providerJSON(c.Rendering), Billing: providerJSON(c.Billing),
		PayerRef: c.PayerRef, PayerID: c.PayerID, MemberID: c.MemberID, Relationship: string(c.Relationship),
		Diagnoses: append([]string{}, c.Diagnoses...), Lines: make([]lineJSON, 0, len(c.Lines)),
		Frequency: string(c.Frequency), OriginalRef: c.OriginalRef, Status: string(c.Status), TotalCents: c.TotalCents,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC()}
	for _, l := range c.Lines {
		out.Lines = append(out.Lines, lineJSON{ServiceDate: l.ServiceDate.UTC().Format(dateLayout), Code: l.Code,
			Modifiers: append([]string{}, l.Modifiers...), Units: l.Units, ChargeCents: l.ChargeCents,
			PlaceOfService: l.PlaceOfService, DiagPointers: append([]int{}, l.DiagPointers...)})
	}
	return out
}

// claimBody is a draft's content. The service sets the id, status, total,
// the payer's electronic id and the timestamps; the client is fixed at
// create and ignored on update.
type claimBody struct {
	ClientID     string       `json:"client_id"`
	Rendering    providerJSON `json:"rendering"`
	Billing      providerJSON `json:"billing"`
	PayerRef     string       `json:"payer_ref"`
	MemberID     string       `json:"member_id"`
	Relationship string       `json:"relationship"`
	Diagnoses    []string     `json:"diagnoses"`
	Lines        []lineJSON   `json:"lines"`
	Frequency    string       `json:"frequency"`
	OriginalRef  string       `json:"original_ref"`
}

func (b claimBody) claim(tenantID string) (claims.Claim, bool) {
	c := claims.Claim{TenantID: tenantID, ClientRef: b.ClientID,
		Rendering: claims.Provider(b.Rendering), Billing: claims.Provider(b.Billing),
		PayerRef: b.PayerRef, MemberID: b.MemberID, Relationship: claims.Relationship(b.Relationship),
		Diagnoses: b.Diagnoses, Frequency: claims.Frequency(b.Frequency), OriginalRef: b.OriginalRef, Synthetic: true}
	if len(b.Lines) > claims.MaxLines {
		return claims.Claim{}, false
	}
	for _, l := range b.Lines {
		d, ok := parseDate(l.ServiceDate)
		if !ok {
			return claims.Claim{}, false
		}
		c.Lines = append(c.Lines, claims.ServiceLine{ServiceDate: d, Code: l.Code, Modifiers: l.Modifiers, Units: l.Units,
			ChargeCents: l.ChargeCents, PlaceOfService: l.PlaceOfService, DiagPointers: l.DiagPointers})
	}
	return c, true
}

func (h *handlers) createClaim(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body claimBody
	if !apihttp.DecodeJSON(w, r, &body, ClaimBodyBytes) || !ids.IsUUID(body.ClientID) {
		badRequest(w)
		return
	}
	c, ok := body.claim(a.TenantID)
	if !ok {
		badRequest(w)
		return
	}
	out, err := h.d.Claims.CreateClaim(r.Context(), a.TenantID, a, c)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, claimToJSON(out))
}

func (h *handlers) updateClaim(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body claimBody
	if !apihttp.DecodeJSON(w, r, &body, ClaimBodyBytes) {
		badRequest(w)
		return
	}
	c, ok := body.claim(a.TenantID)
	if !ok {
		badRequest(w)
		return
	}
	c.ID = id
	out, err := h.d.Claims.UpdateDraft(r.Context(), a.TenantID, a, c)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, claimToJSON(out))
}

func (h *handlers) getClaim(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, err := h.d.Claims.GetClaim(r.Context(), a.TenantID, a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, claimToJSON(c))
}

func (h *handlers) listClaims(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	clientID, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.d.Claims.ListClaims(r.Context(), a.TenantID, a, clientID)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]claimJSON, 0, len(list))
	for _, c := range list {
		out = append(out, claimToJSON(c))
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

type readyBody struct {
	Ready bool `json:"ready"`
}

func (h *handlers) setReady(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body readyBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		badRequest(w)
		return
	}
	if err := h.d.Claims.SetReady(r.Context(), a.TenantID, a, id, body.Ready); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

type submitBody struct {
	ClaimIDs []string `json:"claim_ids"`
}

type submitJSON struct {
	SubmissionID string `json:"submission_id"`
}

// submitBodyBytes holds the service's limit of 999 claim ids.
const submitBodyBytes = 48 << 10

func (h *handlers) submit(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body submitBody
	if !apihttp.DecodeJSON(w, r, &body, submitBodyBytes) {
		badRequest(w)
		return
	}
	for _, id := range body.ClaimIDs {
		if !ids.IsUUID(id) {
			badRequest(w)
			return
		}
	}
	sub, err := h.d.Claims.Submit(r.Context(), a.TenantID, a, body.ClaimIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, submitJSON{SubmissionID: sub})
}

// --- remittances.

type adjustmentJSON struct {
	Group       string `json:"group"`
	Reason      string `json:"reason"`
	AmountCents int64  `json:"amount_cents"`
	Quantity    int    `json:"quantity"`
}

type linePaymentJSON struct {
	LineNumber  int              `json:"line_number"`
	Code        string           `json:"code"`
	Modifiers   []string         `json:"modifiers"`
	ChargeCents int64            `json:"charge_cents"`
	PaidCents   int64            `json:"paid_cents"`
	Units       int              `json:"units"`
	Adjustments []adjustmentJSON `json:"adjustments"`
}

type remitJSON struct {
	ID                      string            `json:"id"`
	ClaimID                 string            `json:"claim_id"`
	PayerClaimControlNumber string            `json:"payer_claim_control_number"`
	StatusCode              string            `json:"status_code"`
	ChargeCents             int64             `json:"charge_cents"`
	PaidCents               int64             `json:"paid_cents"`
	PatientRespCents        int64             `json:"patient_resp_cents"`
	Adjustments             []adjustmentJSON  `json:"adjustments"`
	Lines                   []linePaymentJSON `json:"lines"`
	ReceivedAt              time.Time         `json:"received_at"`
}

func adjustmentsToJSON(in []claims.Adjustment) []adjustmentJSON {
	out := make([]adjustmentJSON, 0, len(in))
	for _, a := range in {
		out = append(out, adjustmentJSON{Group: string(a.Group), Reason: a.Reason, AmountCents: a.AmountCents, Quantity: a.Quantity})
	}
	return out
}

func remitToJSON(r claims.Remittance) remitJSON {
	out := remitJSON{ID: r.ID, ClaimID: r.ClaimRef, PayerClaimControlNumber: r.PayerClaimControlNumber, StatusCode: r.StatusCode,
		ChargeCents: r.ChargeCents, PaidCents: r.PaidCents, PatientRespCents: r.PatientRespCents,
		Adjustments: adjustmentsToJSON(r.Adjustments), Lines: make([]linePaymentJSON, 0, len(r.Lines)), ReceivedAt: r.ReceivedAt.UTC()}
	for _, l := range r.Lines {
		out.Lines = append(out.Lines, linePaymentJSON{LineNumber: l.LineNumber, Code: l.Code, Modifiers: append([]string{}, l.Modifiers...),
			ChargeCents: l.ChargeCents, PaidCents: l.PaidCents, Units: l.Units, Adjustments: adjustmentsToJSON(l.Adjustments)})
	}
	return out
}

func (h *handlers) listRemittances(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.d.Claims.ListRemittances(r.Context(), a.TenantID, a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]remitJSON, 0, len(list))
	for _, rm := range list {
		out = append(out, remitToJSON(rm))
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}
