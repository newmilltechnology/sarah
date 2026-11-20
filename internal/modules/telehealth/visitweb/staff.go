package visitweb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/telehealth"
	"newmill-platform/internal/modules/telehealth/visitsvc"
	"newmill-platform/internal/phiguard"
)

// StaffRoute is one clinician route, for the core server to mount behind its
// sign-in and MFA check. The handler gets the signed-in staff member.
type StaffRoute struct {
	Pattern string
	Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)
}

// VisitService is what the clinician routes need from visitsvc.Service.
type VisitService interface {
	Open(ctx context.Context, a authz.Actor, apptID string) (visitsvc.Opened, error)
	Visit(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error)
	LiveVisitFor(ctx context.Context, a authz.Actor, apptID string) (telehealth.Visit, error)
	Admit(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error)
	End(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, error)
}

// Staff serves the clinician's side of a visit on the staff API.
type Staff struct {
	svc     VisitService
	visits  Visits
	hub     *Hub
	baseURL string
	ice     []ICEServer
	source  ICESource
	poll    time.Duration
}

// NewStaff returns the clinician routes' handler. publicBaseURL is the
// portal listener's address as clients reach it, such as
// "https://portal.example.invalid"; the client's link is built on it.
func NewStaff(svc VisitService, visits Visits, hub *Hub, publicBaseURL string, ice []ICEServer) (*Staff, error) {
	if svc == nil || visits == nil || hub == nil || publicBaseURL == "" {
		return nil, visitsvc.ErrMissingDependency
	}
	if ice == nil {
		ice = []ICEServer{}
	}
	return &Staff{svc: svc, visits: visits, hub: hub, baseURL: strings.TrimSuffix(publicBaseURL, "/"),
		ice: append([]ICEServer{}, ice...), poll: statusPoll}, nil
}

// Routes are the clinician routes, all under /v1/telehealth/.
func (s *Staff) Routes() []StaffRoute {
	return []StaffRoute{
		{"POST /v1/telehealth/visits", s.open},
		{"GET /v1/telehealth/visits", s.find},
		{"GET /v1/telehealth/visits/{id}", s.get},
		{"POST /v1/telehealth/visits/{id}/admit", s.admit},
		{"POST /v1/telehealth/visits/{id}/end", s.end},
		{"GET /v1/telehealth/visits/{id}/events", s.events},
		{"POST /v1/telehealth/visits/{id}/signal", s.signal},
	}
}

type visitJSON struct {
	ID            string      `json:"id"`
	AppointmentID string      `json:"appointmentId"`
	Status        string      `json:"status"`
	ICEServers    []ICEServer `json:"iceServers"`
	// ClientLink is the client's single-use link, returned once, by open.
	ClientLink string `json:"clientLink,omitempty"`
}

func (s *Staff) view(v telehealth.Visit) visitJSON {
	return visitJSON{ID: v.ID, AppointmentID: v.AppointmentID, Status: string(v.Status),
		ICEServers: iceFor(s.ice, s.source, v.ID, telehealth.ClinicianRole)}
}

// fail maps a service error to its status and code; the body never holds
// more than the code.
func fail(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := phiguard.ErrInternal
	if ce := phiguard.ClientOf(err); ce != nil {
		code = ce.Code
	}
	switch {
	case err == visitsvc.ErrConflict || err == visitsvc.ErrNotOpenYet:
		status = http.StatusConflict
	case code == phiguard.ErrNotFound:
		status = http.StatusNotFound
	case code == phiguard.ErrForbidden:
		status = http.StatusForbidden
	case code == phiguard.ErrInvalid:
		status = http.StatusBadRequest
	case code == phiguard.ErrUnauthenticated:
		status = http.StatusUnauthorized
	}
	writeJSON(w, status, map[string]string{"error": string(code)})
}

func (s *Staff) open(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body struct {
		AppointmentID string `json:"appointmentId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body); err != nil {
		fail(w, visitsvc.ErrInvalid)
		return
	}
	o, err := s.svc.Open(r.Context(), a, body.AppointmentID)
	if err != nil {
		fail(w, err)
		return
	}
	out := s.view(o.Visit)
	out.ClientLink = s.baseURL + Prefix + o.Visit.TenantID + "." + o.ClientSecret
	writeJSON(w, http.StatusCreated, out)
}

func (s *Staff) get(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := s.svc.Visit(r.Context(), a, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(v))
}

// SetICE has the routes make each visit's ICE servers with src. Call it
// before serving.
func (s *Staff) SetICE(src ICESource) { s.source = src }

// find returns the open visit of ?appointment_id=, for its own clinician.
func (s *Staff) find(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := s.svc.LiveVisitFor(r.Context(), a, r.URL.Query().Get("appointment_id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(v))
}

func (s *Staff) admit(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := s.svc.Admit(r.Context(), a, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.view(v))
}

func (s *Staff) end(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := s.svc.End(r.Context(), a, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	_ = s.hub.Send(v.TenantID, v.ID, telehealth.ClinicianRole, Message{Type: TypeBye})
	writeJSON(w, http.StatusOK, s.view(v))
}

// own reads the visit for the signaling routes, which run many times a
// minute: the visit must be in the actor's tenant and be theirs. The full
// guard check (and its audit) runs once, when the event stream opens.
func (s *Staff) own(ctx context.Context, a authz.Actor, visitID string) (telehealth.Visit, bool) {
	v, ok, err := s.visits.GetVisit(ctx, a.TenantID, visitID)
	if err != nil || !ok || v.TenantID != a.TenantID || v.ClinicianID != a.UserID || a.UserID == "" {
		return telehealth.Visit{}, false
	}
	return v, true
}

func (s *Staff) signal(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, ok := s.own(r.Context(), a, r.PathValue("id"))
	if !ok {
		fail(w, visitsvc.ErrNotFound)
		return
	}
	var m Message
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxSignalBytes+256)).Decode(&m); err != nil || len(m.Data) > MaxSignalBytes {
		fail(w, visitsvc.ErrInvalid)
		return
	}
	switch m.Type {
	case TypeOffer, TypeICE, TypeBye:
	default:
		fail(w, visitsvc.ErrInvalid)
		return
	}
	if v.Status != telehealth.InProgress {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "not_in_progress"})
		return
	}
	if err := s.hub.Send(v.TenantID, v.ID, telehealth.ClinicianRole, m); err != nil {
		code := "peer_not_connected"
		if errors.Is(err, ErrSlow) {
			code = "peer_slow"
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": code})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Staff) events(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := s.svc.Visit(r.Context(), a, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	stream(w, r, s.hub, s.visits, v, telehealth.ClinicianRole, s.poll)
}
