// Package clinicalhttp is the clinical layer's staff API over the customer
// record: a client's notes and care team, for a caller who has passed MFA.
// It moved out of custhttp (customers split, step 2) so the customer record
// serves customers only. Each service decides who may do what and audits
// it; these handlers only turn HTTP into calls and errors into codes.
package clinicalhttp

import (
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/phiguard"
)

// noteBodyBytes is the body limit of a note write: a note may be long.
const noteBodyBytes = 131072

const dateLayout = "2006-01-02"

// Deps are the services behind the routes. Kick, when set, runs the audit
// outbox relay for a clinic after a care-team change (the core's relay).
type Deps struct {
	Notes    *notes.Service
	CareTeam *careteam.Service
	Kick     func(tenantID string)
}

type handlers struct{ d Deps }

func (h *handlers) kick(tenantID string) {
	if h.d.Kick != nil {
		h.d.Kick(tenantID)
	}
}

// Routes are the clinical routes; a group is left out when its service is
// not set.
func Routes(d Deps) []apihttp.Route {
	h := &handlers{d: d}
	var out []apihttp.Route
	if d.Notes != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/customers/{id}/notes", Handler: h.handleNotesList},
			apihttp.Route{Pattern: "POST /v1/customers/{id}/notes", Handler: h.handleNoteWrite, MaxBody: noteBodyBytes})
	}
	if d.CareTeam != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/customers/{id}/care-team", Handler: h.handleCareTeamList},
			apihttp.Route{Pattern: "POST /v1/customers/{id}/care-team", Handler: h.handleCareTeamAdd},
			apihttp.Route{Pattern: "POST /v1/care-team/end", Handler: h.handleCareTeamEnd},
			apihttp.Route{Pattern: "GET /v1/care-team/pending", Handler: h.handleCareTeamPending})
	}
	return out
}

// writeErr turns a service's error into a status and a code.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, careteam.ErrAlreadyActive), errors.Is(err, careteam.ErrAlreadyEnded):
		apihttp.WriteError(w, http.StatusConflict, phiguard.ErrInvalid)
	case errors.Is(err, careteam.ErrForbidden):
		apihttp.WriteError(w, http.StatusForbidden, phiguard.ErrForbidden)
	case errors.Is(err, careteam.ErrNotFound):
		apihttp.WriteError(w, http.StatusNotFound, phiguard.ErrNotFound)
	case errors.Is(err, careteam.ErrInvalidID), errors.Is(err, careteam.ErrEndBeforeStart):
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
	default:
		apihttp.WriteServiceError(w, err)
	}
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

func (h *handlers) handleNotesList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.d.Notes.List(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]noteJSON, 0, len(list))
	for _, n := range list {
		out = append(out, noteJSON{ID: n.ID, AuthorUserID: n.AuthorUserID, Kind: n.Kind, AmendsNoteID: n.AmendsNoteID,
			SessionDate: n.SessionDate.Format(dateLayout), Body: n.Body, CreatedAt: n.CreatedAt})
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

func (h *handlers) handleNoteWrite(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body noteWriteBody
	if !apihttp.DecodeJSON(w, r, &body, noteBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	day, err := time.Parse(dateLayout, body.SessionDate)
	if err != nil {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	n, err := h.d.Notes.Write(r.Context(), a, id, body.Kind, body.AmendsNoteID, day, body.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: n.ID})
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

func (h *handlers) handleCareTeamList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	h.kick(a.TenantID)
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	list, err := h.d.CareTeam.ListActiveForClient(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, membersJSON(list))
}

func (h *handlers) handleCareTeamAdd(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body careTeamAddBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	m, err := h.d.CareTeam.Add(r.Context(), a, body.ClinicianID, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	h.kick(a.TenantID)
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: m.ID})
}

func (h *handlers) handleCareTeamEnd(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body careTeamEndBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.CareTeam.End(r.Context(), a, body.MemberID); err != nil {
		writeErr(w, err)
		return
	}
	h.kick(a.TenantID)
	apihttp.WriteNoContent(w)
}

func (h *handlers) handleCareTeamPending(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	h.kick(a.TenantID)
	list, err := h.d.CareTeam.Pending(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, membersJSON(list))
}
