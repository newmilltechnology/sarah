package server

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/estimates/esthttp"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// The data routes: the client record, its clinical notes, the care team and
// the schedule, for a session that has passed MFA. Each service decides who
// may do what and audits it; these handlers only turn HTTP into calls and
// errors into codes. A group of routes is mounted only when its service is
// set in Deps; otherwise its paths answer 404 as unknown routes do.

// noteBodyBytes is the body limit of a note write: a note may be long.
const noteBodyBytes = 131072

// AppointmentTypes lists a clinic's appointment types (catalogpg).
type AppointmentTypes interface {
	AppointmentTypes(ctx context.Context, tenantID string) ([]scheduling.AppointmentType, error)
}

// DataDeps are the services behind the data routes.
type DataDeps struct {
	Clients   *clientsvc.Service
	Notes     *notes.Service
	CareTeam  *careteam.Service
	Schedule  *schedsvc.Service
	ApptTypes AppointmentTypes
	Estimates *esthttp.Deps // Good Faith Estimates and superbills; nil mounts nothing
	// Modules are routes a module mounts behind the same sign-in and MFA
	// check as the routes above; each handler gets the caller as an
	// authz.Actor and decides and audits for itself.
	Modules []ModuleRoute
	// Files runs the upload path (internal/uploads); nil, or no Uploads,
	// mounts no upload route.
	Files *uploads.Service
	// Uploads are the kinds of file modules take through Files.
	Uploads []uploads.Kind
}

// ModuleRoute is one route a module mounts: a net/http pattern under
// /v1/<module>/ and its handler.
type ModuleRoute struct {
	Pattern string
	Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)
}

func (s *server) dataRoutes(mux *http.ServeMux) {
	d := s.deps.Data
	mux.HandleFunc("GET /v1/staff", s.withActor(s.handleStaff))
	if d.Clients != nil {
		mux.HandleFunc("GET /v1/clients", s.withActor(s.handleClientsList))
		mux.HandleFunc("POST /v1/clients", s.withActor(s.handleClientCreate))
		mux.HandleFunc("GET /v1/clients/{id}", s.withActor(s.handleClientGet))
		mux.HandleFunc("POST /v1/clients/{id}", s.withActor(s.handleClientUpdate))
		mux.HandleFunc("POST /v1/clients/{id}/status", s.withActor(s.handleClientStatus))
	}
	if d.Notes != nil {
		mux.HandleFunc("GET /v1/clients/{id}/notes", s.withActor(s.handleNotesList))
		mux.HandleFunc("POST /v1/clients/{id}/notes", s.withActor(s.handleNoteWrite))
	}
	if d.CareTeam != nil {
		mux.HandleFunc("GET /v1/clients/{id}/care-team", s.withActor(s.handleCareTeamList))
		mux.HandleFunc("POST /v1/clients/{id}/care-team", s.withActor(s.handleCareTeamAdd))
		mux.HandleFunc("POST /v1/care-team/end", s.withActor(s.handleCareTeamEnd))
		mux.HandleFunc("GET /v1/care-team/pending", s.withActor(s.handleCareTeamPending))
	}
	if d.Schedule != nil {
		mux.HandleFunc("GET /v1/appointments", s.withActor(s.handleApptList))
		mux.HandleFunc("POST /v1/appointments", s.withActor(s.handleApptBook))
		mux.HandleFunc("POST /v1/appointments/{id}/move", s.withActor(s.handleApptMove))
		mux.HandleFunc("POST /v1/appointments/{id}/cancel", s.withActor(s.handleApptCancel))
		mux.HandleFunc("POST /v1/appointments/{id}/attendance", s.withActor(s.handleApptAttendance))
	}
	if d.ApptTypes != nil {
		mux.HandleFunc("GET /v1/appointment-types", s.withActor(s.handleApptTypes))
	}
	d.Estimates.Mount(mux, func(h esthttp.ActorHandler) http.HandlerFunc { return s.withActor(h) })
	for _, m := range d.Modules {
		if err := checkModulePattern(m.Pattern); err != nil || m.Handler == nil {
			panic("server: module route pattern not allowed")
		}
		h := m.Handler
		mux.HandleFunc(m.Pattern, s.withActor(func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
			r.Body = http.MaxBytesReader(w, r.Body, moduleBodyBytes)
			h(w, r, a)
		}))
	}
}

// moduleBodyBytes is the body limit of every module route.
const moduleBodyBytes = 64 << 10

// coreSegments are the first path segments under /v1/ the core serves; no
// module may mount a route there.
var coreSegments = map[string]bool{
	"login": true, "mfa": true, "logout": true, "me": true, "admin": true, "clients": true,
	"appointments": true, "appointment-types": true, "keys": true, "staff": true, "enroll": true, "care-team": true,
}

var (
	patternMethodRE  = regexp.MustCompile(`^[A-Z]+$`)
	moduleSegmentRE  = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	errModulePattern = errors.New("server: module route pattern not allowed")
)

// checkModulePattern accepts "[METHOD ]/v1/<module>/..." where <module> is a
// lower-case segment the core does not serve.
func checkModulePattern(p string) error {
	path := p
	if method, rest, ok := strings.Cut(p, " "); ok {
		if !patternMethodRE.MatchString(method) {
			return errModulePattern
		}
		path = rest
	}
	rest, ok := strings.CutPrefix(path, "/v1/")
	if !ok {
		return errModulePattern
	}
	seg, after, ok := strings.Cut(rest, "/")
	if !ok || after == "" || !moduleSegmentRE.MatchString(seg) || coreSegments[seg] {
		return errModulePattern
	}
	return nil
}

// actorHandler is a handler that runs with the caller's actor.
type actorHandler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// withActor resolves a verified, enabled caller to an authz.Actor.
func (s *server) withActor(h actorHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, u, ok := s.verifiedSession(w, r)
		if !ok {
			return
		}
		h(w, r, authz.Actor{TenantID: sess.TenantID, UserID: u.ID, Role: u.Role, MFAVerified: true})
	}
}

// writeServiceError turns a service's error into a status and a code. The
// error's text never reaches the client.
func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, schedsvc.ErrConflict),
		errors.Is(err, careteam.ErrAlreadyActive), errors.Is(err, careteam.ErrAlreadyEnded):
		writeError(w, http.StatusConflict, phiguard.ErrInvalid)
		return
	case errors.Is(err, careteam.ErrForbidden):
		writeError(w, http.StatusForbidden, phiguard.ErrForbidden)
		return
	case errors.Is(err, careteam.ErrNotFound):
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	case errors.Is(err, careteam.ErrInvalidID), errors.Is(err, careteam.ErrEndBeforeStart):
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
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
	case phiguard.ErrUnauthenticated:
		status = http.StatusUnauthorized
	}
	writeError(w, status, code)
}

// pathID returns the {id} path value when it is a canonical uuid.
func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return "", false
	}
	return id, true
}

// --- staff.

type staffItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// handleStaff lists the clinic's enabled staff: ids, names and roles only,
// so the schedule can name clinicians and an admin can pick one.
func (s *server) handleStaff(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	lister, ok := s.deps.Users.(users.Lister)
	if !ok {
		writeError(w, http.StatusNotFound, phiguard.ErrNotFound)
		return
	}
	list, err := lister.ListByTenant(r.Context(), a.TenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]staffItem, 0, len(list))
	for _, u := range list {
		if u.DisabledAt != nil {
			continue
		}
		out = append(out, staffItem{ID: u.ID, DisplayName: u.DisplayName, Role: string(u.Role)})
	}
	writeJSON(w, http.StatusOK, out)
}

// --- clients.

type clientSummaryJSON struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Status        string `json:"status"`
	LegalName     string `json:"legal_name"`
	PreferredName string `json:"preferred_name"`
	DateOfBirth   string `json:"date_of_birth"`
}

// ClientJSON is the wire form of a client record.
type ClientJSON struct {
	ID                    string   `json:"id,omitempty"`
	LegalName             string   `json:"legal_name"`
	PreferredName         string   `json:"preferred_name"`
	Pronouns              string   `json:"pronouns"`
	DateOfBirth           string   `json:"date_of_birth"` // YYYY-MM-DD or ""
	Phone                 string   `json:"phone"`
	Email                 string   `json:"email"`
	AddressLine1          string   `json:"address_line1"`
	AddressLine2          string   `json:"address_line2"`
	City                  string   `json:"city"`
	Region                string   `json:"region"`
	PostalCode            string   `json:"postal_code"`
	ReminderChannels      []string `json:"reminder_channels"`
	AllowVoicemail        bool     `json:"allow_voicemail"`
	EmergencyName         string   `json:"emergency_name"`
	EmergencyRelationship string   `json:"emergency_relationship"`
	EmergencyPhone        string   `json:"emergency_phone"`
	Status                string   `json:"status,omitempty"`
	Synthetic             bool     `json:"synthetic"`
}

const dateLayout = "2006-01-02"

func clientToJSON(c clientrecord.Client) ClientJSON {
	out := ClientJSON{
		ID: c.ID, LegalName: c.LegalName, PreferredName: c.PreferredName, Pronouns: c.Pronouns,
		Phone: c.Phone, Email: c.Email, AddressLine1: c.AddressLine1, AddressLine2: c.AddressLine2,
		City: c.City, Region: c.Region, PostalCode: c.PostalCode,
		AllowVoicemail: c.ContactPrefs.AllowVoicemail, EmergencyName: c.EmergencyContact.Name,
		EmergencyRelationship: c.EmergencyContact.Relationship, EmergencyPhone: c.EmergencyContact.Phone,
		Status: string(c.Status), Synthetic: c.Synthetic, ReminderChannels: []string{},
	}
	if !c.DateOfBirth.IsZero() {
		out.DateOfBirth = c.DateOfBirth.Format(dateLayout)
	}
	for _, ch := range c.ContactPrefs.Channels {
		out.ReminderChannels = append(out.ReminderChannels, string(ch))
	}
	return out
}

func clientFromJSON(in ClientJSON) (clientrecord.Client, bool) {
	c := clientrecord.Client{
		ID: in.ID, LegalName: in.LegalName, PreferredName: in.PreferredName, Pronouns: in.Pronouns,
		Phone: in.Phone, Email: in.Email, AddressLine1: in.AddressLine1, AddressLine2: in.AddressLine2,
		City: in.City, Region: in.Region, PostalCode: in.PostalCode,
		ContactPrefs: clientrecord.ContactPrefs{AllowVoicemail: in.AllowVoicemail},
		EmergencyContact: clientrecord.EmergencyContact{
			Name: in.EmergencyName, Relationship: in.EmergencyRelationship, Phone: in.EmergencyPhone,
		},
		// Synthetic data only, whatever the request says (Synthetic-Data
		// Rule v1).
		Synthetic: true,
	}
	if in.DateOfBirth != "" {
		dob, err := time.Parse(dateLayout, in.DateOfBirth)
		if err != nil {
			return clientrecord.Client{}, false
		}
		c.DateOfBirth = dob
	}
	for _, ch := range in.ReminderChannels {
		switch clientapi.Channel(ch) {
		case clientapi.ChannelEmail, clientapi.ChannelSMS:
			c.ContactPrefs.Channels = append(c.ContactPrefs.Channels, clientapi.Channel(ch))
		default:
			return clientrecord.Client{}, false
		}
	}
	return c, true
}

func (s *server) handleClientsList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := s.deps.Data.Clients.ListClientSummaries(r.Context(), a.TenantID, a)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]clientSummaryJSON, 0, len(list))
	for _, c := range list {
		row := clientSummaryJSON{ID: c.ID, DisplayName: c.DisplayName, Status: string(c.Status), LegalName: c.LegalName, PreferredName: c.PreferredName}
		if !c.DateOfBirth.IsZero() {
			row.DateOfBirth = c.DateOfBirth.Format(dateLayout)
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleClientGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := s.deps.Data.Clients.GetClient(r.Context(), a.TenantID, a, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, clientToJSON(c))
}

func (s *server) handleClientCreate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body ClientJSON
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = ""
	c, ok := clientFromJSON(body)
	if !ok {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := s.deps.Data.Clients.CreateClient(r.Context(), a.TenantID, a, c)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, keyIDResponse{ID: id})
}

func (s *server) handleClientUpdate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body ClientJSON
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = id
	c, ok := clientFromJSON(body)
	if !ok {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := s.deps.Data.Clients.UpdateDetails(r.Context(), a.TenantID, a, c); err != nil {
		writeServiceError(w, err)
		return
	}
	writeNoContent(w)
}

type statusBody struct {
	Status string `json:"status"`
}

func (s *server) handleClientStatus(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body statusBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	to := clientrecord.Status(body.Status)
	switch to {
	case clientrecord.StatusActive, clientrecord.StatusDischarged, clientrecord.StatusArchived:
	default:
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := s.deps.Data.Clients.SetStatus(r.Context(), a.TenantID, a, id, to); err != nil {
		writeServiceError(w, err)
		return
	}
	writeNoContent(w)
}

// --- notes.

type noteJSON struct {
	ID           string    `json:"id"`
	AuthorUserID string    `json:"author_user_id"`
	Kind         string    `json:"kind"`
	AmendsNoteID string    `json:"amends_note_id,omitempty"`
	SessionDate  string    `json:"session_date"`
	Body         string    `json:"body"`
	CreatedAt    time.Time `json:"created_at"`
}

type noteWriteBody struct {
	Kind         string `json:"kind"`
	AmendsNoteID string `json:"amends_note_id"`
	SessionDate  string `json:"session_date"`
	Body         string `json:"body"`
}

func (s *server) handleNotesList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := s.deps.Data.Notes.List(r.Context(), a, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]noteJSON, 0, len(list))
	for _, n := range list {
		out = append(out, noteJSON{ID: n.ID, AuthorUserID: n.AuthorUserID, Kind: n.Kind, AmendsNoteID: n.AmendsNoteID,
			SessionDate: n.SessionDate.Format(dateLayout), Body: n.Body, CreatedAt: n.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleNoteWrite(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body noteWriteBody
	if !decodeJSONLimit(w, r, &body, noteBodyBytes) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	day, err := time.Parse(dateLayout, body.SessionDate)
	if err != nil {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	n, err := s.deps.Data.Notes.Write(r.Context(), a, id, body.Kind, body.AmendsNoteID, day, body.Body)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, keyIDResponse{ID: n.ID})
}

// --- care team.

type memberJSON struct {
	ID          string     `json:"id"`
	ClinicianID string     `json:"clinician_id"`
	ClientRef   string     `json:"client_id"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
	Pending     bool       `json:"pending"`
}

func membersJSON(list []careteam.Member) []memberJSON {
	out := make([]memberJSON, 0, len(list))
	for _, m := range list {
		out = append(out, memberJSON{ID: m.ID, ClinicianID: m.ClinicianID, ClientRef: m.ClientRef,
			StartedAt: m.StartedAt, EndedAt: m.EndedAt, Pending: m.ActivatedAt == nil})
	}
	return out
}

type careTeamAddBody struct {
	ClinicianID string `json:"clinician_id"`
}

type careTeamEndBody struct {
	MemberID string `json:"member_id"`
}

func (s *server) handleCareTeamList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	s.kickRelay(a.TenantID)
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := s.deps.Data.CareTeam.ListActiveForClient(r.Context(), a, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, membersJSON(list))
}

func (s *server) handleCareTeamAdd(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body careTeamAddBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	m, err := s.deps.Data.CareTeam.Add(r.Context(), a, body.ClinicianID, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	s.kickRelay(a.TenantID)
	writeJSON(w, http.StatusCreated, keyIDResponse{ID: m.ID})
}

func (s *server) handleCareTeamEnd(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body careTeamEndBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := s.deps.Data.CareTeam.End(r.Context(), a, body.MemberID); err != nil {
		writeServiceError(w, err)
		return
	}
	s.kickRelay(a.TenantID)
	writeNoContent(w)
}

func (s *server) handleCareTeamPending(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	s.kickRelay(a.TenantID)
	list, err := s.deps.Data.CareTeam.Pending(r.Context(), a)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, membersJSON(list))
}

// --- schedule.

type apptJSON struct {
	ID          string    `json:"id"`
	ClinicianID string    `json:"clinician_id"`
	ClientRef   string    `json:"client_id"`
	TypeID      string    `json:"type_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Status      string    `json:"status"`
}

type busyJSON struct {
	ClinicianID string    `json:"clinician_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

type apptListJSON struct {
	Appointments []apptJSON `json:"appointments"`
	Busy         []busyJSON `json:"busy"`
}

func apptToJSON(a scheduling.Appointment) apptJSON {
	return apptJSON{ID: a.ID, ClinicianID: a.ClinicianID, ClientRef: a.ClientRef, TypeID: a.TypeID,
		Start: a.Start.UTC(), End: a.End.UTC(), Status: string(a.Status)}
}

func (s *server) handleApptList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	clinician := q.Get("clinician")
	if err1 != nil || err2 != nil || (clinician != "" && !ids.IsUUID(clinician)) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	full, busy, err := s.deps.Data.Schedule.List(r.Context(), a, clinician, from, to)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := apptListJSON{Appointments: make([]apptJSON, 0, len(full)), Busy: make([]busyJSON, 0, len(busy))}
	for _, ap := range full {
		out.Appointments = append(out.Appointments, apptToJSON(ap))
	}
	for _, b := range busy {
		out.Busy = append(out.Busy, busyJSON{ClinicianID: b.ClinicianID, Start: b.Start.UTC(), End: b.End.UTC()})
	}
	writeJSON(w, http.StatusOK, out)
}

type apptBookBody struct {
	ClinicianID string    `json:"clinician_id"`
	ClientRef   string    `json:"client_id"`
	TypeID      string    `json:"type_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

func (s *server) handleApptBook(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body apptBookBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := ids.NewUUID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	now := s.now().UTC()
	appt, err := s.deps.Data.Schedule.Book(r.Context(), a, scheduling.Appointment{
		ID: id, TenantID: a.TenantID, ClinicianID: body.ClinicianID, ClientRef: body.ClientRef, TypeID: body.TypeID,
		Start: body.Start.UTC(), End: body.End.UTC(), Status: scheduling.Booked, Synthetic: true,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, apptToJSON(appt))
}

type apptMoveBody struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (s *server) handleApptMove(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body apptMoveBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	appt, err := s.deps.Data.Schedule.Move(r.Context(), a, id, body.Start.UTC(), body.End.UTC())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apptToJSON(appt))
}

func (s *server) handleApptCancel(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	appt, err := s.deps.Data.Schedule.Cancel(r.Context(), a, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apptToJSON(appt))
}

type attendanceBody struct {
	Attended bool `json:"attended"`
}

func (s *server) handleApptAttendance(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body attendanceBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	appt, err := s.deps.Data.Schedule.MarkAttendance(r.Context(), a, id, body.Attended)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apptToJSON(appt))
}

type apptTypeJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Minutes int    `json:"minutes"`
}

func (s *server) handleApptTypes(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := s.deps.Data.ApptTypes.AppointmentTypes(r.Context(), a.TenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]apptTypeJSON, 0, len(list))
	for _, t := range list {
		out = append(out, apptTypeJSON{ID: t.ID, Name: t.Name, Minutes: int(t.Length / time.Minute)})
	}
	writeJSON(w, http.StatusOK, out)
}

// kickRelay moves the clinic's pending care-team records into the chain,
// best effort: a record that cannot move now stays pending, shown by
// /v1/care-team/pending, and is retried on the next care-team call.
func (s *server) kickRelay(tenantID string) {
	if s.deps.Relay == nil {
		return
	}
	if _, err := s.deps.Relay.Run(context.Background(), tenantID); err != nil {
		s.logAttr("care_team.relay", "error", phiguard.ErrInternal)
	}
}
