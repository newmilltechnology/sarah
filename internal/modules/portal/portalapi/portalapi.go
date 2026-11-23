// Package portalapi is the portal's staff API: JSON routes the core server
// mounts behind its own sign-in and MFA check (server.DataDeps.Modules), so
// each handler gets the caller as an authz.Actor. The portal Service decides
// who may do what and audits it; these handlers only turn HTTP into calls
// and errors into codes, in the core's style: {"error": "<code>"}.
//
// A link's token leaves the server once, in the answer to the request that
// made it, for staff to copy. Nothing here logs.
package portalapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/phiguard"
)

// Route is one staff route: a net/http pattern and a handler that runs with
// the signed-in, MFA-verified caller.
type Route struct {
	Pattern string
	Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)
}

// Config is what the routes need besides the Service.
type Config struct {
	// PublicBaseURL is the portal listener's address as people reach it,
	// such as "https://localhost:8444". Empty leaves link answers with the
	// path only. It is used when Listener is nil.
	PublicBaseURL string
	// Listener, when set, says whether the portal's public listener runs
	// and where; while it does not, making a link answers 503
	// {"error":"portal_off"}. Nil means it runs, at PublicBaseURL.
	Listener *Listener
	// Purposes is the build's link purposes, for the generic link routes;
	// nil knows none, so they refuse every purpose.
	Purposes *portal.Purposes
}

// CodePortalOff is the error code of a link asked for while the portal's
// public listener is off: a link made then could not be opened.
const CodePortalOff = "portal_off"

// Listener is whether the portal's public listener runs, and the address
// people reach it at. The staff routes are mounted whether it runs or not;
// cmd/server starts it when NEWMILL_PORTAL_ADDR is set. It is safe for
// concurrent use.
type Listener struct {
	mu   sync.RWMutex
	on   bool
	base string
}

// Start records that the listener runs at baseURL.
func (l *Listener) Start(baseURL string) {
	l.mu.Lock()
	l.on, l.base = true, strings.TrimRight(baseURL, "/")
	l.mu.Unlock()
}

// On reports whether the listener runs.
func (l *Listener) On() bool {
	on, _ := l.state()
	return on
}

func (l *Listener) state() (bool, string) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.on, l.base
}

// Body limits.
const (
	smallBody = 4 << 10
	formBody  = 64 << 10
)

type api struct {
	svc      *portal.Service
	base     string
	listener *Listener
	purposes *portal.Purposes
}

// publicState reports whether links can be made, and the base URL their
// answers carry.
func (a *api) publicState() (bool, string) {
	if a.listener == nil {
		return true, a.base
	}
	return a.listener.state()
}

// Routes returns the staff routes over svc.
func Routes(svc *portal.Service, c Config) []Route {
	a := &api{svc: svc, base: strings.TrimRight(c.PublicBaseURL, "/"), listener: c.Listener, purposes: c.Purposes}
	return []Route{
		// Links of any registered purpose.
		{"POST /v1/portal/links", a.purposeLinkMake},
		{"GET /v1/portal/subjects/{id}/links", a.subjectLinksList},
		{"POST /v1/portal/links/{id}/revoke", a.linkRevoke},
		// Clinical layer (plan v2): the forms, intake links and submissions
		// routes are intake and move there; wording left as is. The two
		// client link routes are the window's, thin wrappers over intake.
		{"GET /v1/portal/forms", a.formsList},
		{"POST /v1/portal/forms", a.formAdd},
		{"POST /v1/portal/clients/{id}/links", a.linkMake},
		{"GET /v1/portal/clients/{id}/links", a.linksList},
		{"GET /v1/portal/clients/{id}/submissions", a.submissionsList},
		{"GET /v1/portal/submissions/{id}", a.submissionGet},
		// Booking requests: the neutral portal.
		{"GET /v1/portal/booking-requests", a.bookingsList},
		{"POST /v1/portal/booking-requests/{id}/confirm", a.bookingConfirm},
		{"POST /v1/portal/booking-requests/{id}/decline", a.bookingDecline},
	}
}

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
	if errors.Is(err, portal.ErrConflict) {
		status = http.StatusConflict
	}
	writeError(w, status, code)
}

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
// fields.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return false
	}
	return true
}

// --- forms.

type formJSON struct {
	ID        string             `json:"id,omitempty"`
	Name      string             `json:"name"`
	Version   int                `json:"version"`
	Fields    []portal.FormField `json:"fields"`
	CreatedAt *time.Time         `json:"created_at,omitempty"`
}

func formToJSON(f portal.Form) formJSON {
	at := f.CreatedAt
	return formJSON{ID: f.ID, Name: f.Name, Version: f.Version, Fields: f.Fields, CreatedAt: &at}
}

func (a *api) formsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	forms, err := a.svc.Forms(r.Context(), actor)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]formJSON, 0, len(forms))
	for _, f := range forms {
		out = append(out, formToJSON(f))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) formAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in formJSON
	if !readJSON(w, r, formBody, &in) {
		return
	}
	if in.ID != "" || in.CreatedAt != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	f, err := a.svc.AddForm(r.Context(), actor, portal.Form{Name: in.Name, Version: in.Version, Fields: in.Fields})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, formToJSON(f))
}

// --- links.

type linkBody struct {
	FormID       string `json:"form_id"`
	LifetimeDays int    `json:"lifetime_days,omitempty"`
}

type linkJSON struct {
	LinkID    string    `json:"link_id"`
	ClientID  string    `json:"client_id"`
	FormID    string    `json:"form_id"`
	ExpiresAt time.Time `json:"expires_at"`
	// Path and URL carry the token: shown once, to copy to the client.
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
}

// IntakePath is the path of a link's intake page.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func IntakePath(tenantID, token string) string {
	return "/portal/intake/" + portal.LinkRef(tenantID, token)
}

func (a *api) linkMake(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	clientID, ok := pathID(w, r)
	if !ok {
		return
	}
	var in linkBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if in.LifetimeDays < 0 || in.LifetimeDays > int(portal.MaxLinkLifetime/(24*time.Hour)) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	on, base := a.publicState()
	if !on {
		writePortalOff(w)
		return
	}
	token, l, err := a.svc.MakeLink(r.Context(), actor, clientID, in.FormID, time.Duration(in.LifetimeDays)*24*time.Hour)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := linkJSON{LinkID: l.ID, ClientID: l.SubjectID, FormID: l.RefID, ExpiresAt: l.ExpiresAt,
		Path: IntakePath(l.TenantID, token)}
	if base != "" {
		out.URL = base + out.Path
	}
	writeJSON(w, http.StatusCreated, out)
}

// writePortalOff answers a link asked for while the public listener is off.
func writePortalOff(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": CodePortalOff})
}

// LinkPath is the path of a link's page, of any purpose.
func LinkPath(tenantID, token string) string {
	return "/portal/l/" + portal.LinkRef(tenantID, token)
}

type purposeLinkBody struct {
	Purpose      string `json:"purpose"`
	SubjectID    string `json:"subject_id"`
	RefID        string `json:"ref_id,omitempty"`
	LifetimeDays int    `json:"lifetime_days,omitempty"`
}

type purposeLinkJSON struct {
	LinkID    string    `json:"link_id"`
	Purpose   string    `json:"purpose"`
	SubjectID string    `json:"subject_id"`
	RefID     string    `json:"ref_id"`
	ExpiresAt time.Time `json:"expires_at"`
	// Path and URL carry the token: shown once, to copy to the person.
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
}

// purposeLinkMake makes a link of any registered purpose, gated by the
// portal's baseline, the purpose's Authorize and its CheckRef. A purpose this
// build does not register
// is 400.
func (a *api) purposeLinkMake(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in purposeLinkBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	if in.LifetimeDays < 0 || in.LifetimeDays > int(portal.MaxLinkLifetime/(24*time.Hour)) ||
		!ids.IsUUID(in.SubjectID) || (in.RefID != "" && !ids.IsUUID(in.RefID)) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	p, ok := a.purposes.Lookup(in.Purpose)
	if !ok {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	on, base := a.publicState()
	if !on {
		writePortalOff(w)
		return
	}
	token, l, err := a.svc.MakeLinkFor(r.Context(), actor, p, in.SubjectID, in.RefID, time.Duration(in.LifetimeDays)*24*time.Hour)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := purposeLinkJSON{LinkID: l.ID, Purpose: l.Purpose, SubjectID: l.SubjectID, RefID: l.RefID, ExpiresAt: l.ExpiresAt,
		Path: LinkPath(l.TenantID, token)}
	if base != "" {
		out.URL = base + out.Path
	}
	writeJSON(w, http.StatusCreated, out)
}

type subjectLinkJSON struct {
	LinkID    string    `json:"link_id"`
	Purpose   string    `json:"purpose"`
	SubjectID string    `json:"subject_id"`
	RefID     string    `json:"ref_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// State is open, used, locked, revoked or expired.
	State string `json:"state"`
}

// subjectLinksList lists a subject's links, status only, of one purpose
// (?purpose=, gated by its Authorize) or of every purpose (gated as the
// intake list always was, OpRevokeLink).
func (a *api) subjectLinksList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	subjectID, ok := pathID(w, r)
	if !ok {
		return
	}
	var purpose *portal.Purpose
	if key := r.URL.Query().Get("purpose"); key != "" {
		p, ok := a.purposes.Lookup(key)
		if !ok {
			writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
			return
		}
		purpose = &p
	}
	list, err := a.svc.LinksFor(r.Context(), actor, subjectID, purpose)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]subjectLinkJSON, 0, len(list))
	for _, l := range list {
		out = append(out, subjectLinkJSON{LinkID: l.ID, Purpose: l.Purpose, SubjectID: l.SubjectID, RefID: l.RefID,
			CreatedAt: l.CreatedAt, ExpiresAt: l.ExpiresAt, State: openState(l.State)})
	}
	writeJSON(w, http.StatusOK, out)
}

// openState is a link state as staff read it: "open" for a usable link.
func openState(s string) string {
	if s == portal.ReasonOK {
		return "open"
	}
	return s
}

func (a *api) linkRevoke(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.svc.RevokeLink(r.Context(), actor, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- submissions.

type statusJSON struct {
	ID          string    `json:"id"`
	ClientID    string    `json:"client_id"`
	FormID      string    `json:"form_id"`
	FormVersion int       `json:"form_version"`
	SubmittedAt time.Time `json:"submitted_at"`
}

type submissionJSON struct {
	statusJSON
	Answers map[string]string `json:"answers"`
}

func (a *api) submissionsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	clientID, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := a.svc.SubmissionStatuses(r.Context(), actor, clientID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]statusJSON, 0, len(list))
	for _, s := range list {
		out = append(out, statusJSON{ID: s.ID, ClientID: s.ClientID, FormID: s.FormID, FormVersion: s.FormVersion, SubmittedAt: s.SubmittedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) submissionGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s, err := a.svc.Submission(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, submissionJSON{
		statusJSON: statusJSON{ID: s.ID, ClientID: s.ClientID, FormID: s.FormID, FormVersion: s.FormVersion, SubmittedAt: s.SubmittedAt},
		Answers:    map[string]string(s.Answers),
	})
}

// --- booking requests.

type bookingJSON struct {
	ID                string     `json:"id"`
	StaffID           string     `json:"staff_id"`
	AppointmentTypeID string     `json:"appointment_type_id"`
	Start             time.Time  `json:"start"`
	End               time.Time  `json:"end"`
	RequesterName     string     `json:"requester_name"`
	RequesterContact  string     `json:"requester_contact"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	DecidedBy         string     `json:"decided_by,omitempty"`
	DecidedAt         *time.Time `json:"decided_at,omitempty"`
	AppointmentID     string     `json:"appointment_id,omitempty"`
}

func bookingToJSON(b portal.BookingRequest) bookingJSON {
	return bookingJSON{ID: b.ID, StaffID: b.StaffID, AppointmentTypeID: b.AppointmentTypeID, Start: b.Start, End: b.End,
		RequesterName: b.RequesterName, RequesterContact: b.RequesterContact, Status: b.Status, CreatedAt: b.CreatedAt,
		DecidedBy: b.DecidedBy, DecidedAt: b.DecidedAt, AppointmentID: b.AppointmentID}
}

func (a *api) bookingsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	status := r.URL.Query().Get("status")
	if !portal.ValidStatusFilter(status) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	list, err := a.svc.BookingRequests(r.Context(), actor, status)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]bookingJSON, 0, len(list))
	for _, b := range list {
		out = append(out, bookingToJSON(b))
	}
	writeJSON(w, http.StatusOK, out)
}

type confirmBody struct {
	CustomerID string `json:"customer_id"`
}

func (a *api) bookingConfirm(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in confirmBody
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	b, err := a.svc.ConfirmBooking(r.Context(), actor, id, in.CustomerID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bookingToJSON(b))
}

func (a *api) bookingDecline(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.svc.DeclineBooking(r.Context(), actor, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type linkStatusJSON struct {
	LinkID    string    `json:"link_id"`
	ClientID  string    `json:"client_id"`
	FormID    string    `json:"form_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// State is open, used, locked, revoked or expired.
	State string `json:"state"`
	// PublicOn is whether the portal's public listener runs, so the link
	// can be reached: status only, the same on every row.
	PublicOn bool `json:"public_on"`
}

func (a *api) linksList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	clientID, ok := pathID(w, r)
	if !ok {
		return
	}
	// The client's intake links, gated as they always were.
	on, _ := a.publicState()
	list, err := a.svc.LinksFor(r.Context(), actor, clientID, nil)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]linkStatusJSON, 0, len(list))
	for _, l := range list {
		if l.Purpose != portal.PurposeIntake {
			continue
		}
		out = append(out, linkStatusJSON{LinkID: l.ID, ClientID: l.SubjectID, FormID: l.RefID, CreatedAt: l.CreatedAt,
			ExpiresAt: l.ExpiresAt, State: openState(l.State), PublicOn: on})
	}
	writeJSON(w, http.StatusOK, out)
}
