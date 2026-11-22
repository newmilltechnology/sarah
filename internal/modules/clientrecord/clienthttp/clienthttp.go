// Package clienthttp is the client record's staff API: clients, their notes
// and their care team, for a caller who has passed MFA. It moved out of the
// core server (plan v2 step 2, 2026-11-22) so a build without the client
// record has none of it. Each service decides who may do what and audits
// it; these handlers only turn HTTP into calls and errors into codes.
package clienthttp

import (
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientsvc"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/phiguard"
)

// noteBodyBytes is the body limit of a note write: a note may be long.
const noteBodyBytes = 131072

// Deps are the services behind the routes. Kick, when set, runs the audit
// outbox relay for a clinic after a care-team change (the core's relay).
type Deps struct {
	Clients  *clientsvc.Service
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

// Routes are the client record's routes; a group is left out when its
// service is not set.
func Routes(d Deps) []apihttp.Route {
	h := &handlers{d: d}
	var out []apihttp.Route
	if d.Clients != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/clients", Handler: h.handleClientsList},
			apihttp.Route{Pattern: "POST /v1/clients", Handler: h.handleClientCreate},
			apihttp.Route{Pattern: "GET /v1/clients/{id}", Handler: h.handleClientGet},
			apihttp.Route{Pattern: "POST /v1/clients/{id}", Handler: h.handleClientUpdate},
			apihttp.Route{Pattern: "POST /v1/clients/{id}/status", Handler: h.handleClientStatus})
	}
	if d.Notes != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/clients/{id}/notes", Handler: h.handleNotesList},
			apihttp.Route{Pattern: "POST /v1/clients/{id}/notes", Handler: h.handleNoteWrite, MaxBody: noteBodyBytes})
	}
	if d.CareTeam != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/clients/{id}/care-team", Handler: h.handleCareTeamList},
			apihttp.Route{Pattern: "POST /v1/clients/{id}/care-team", Handler: h.handleCareTeamAdd},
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

func (h *handlers) handleClientsList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Clients.ListClientSummaries(r.Context(), a.TenantID, a)
	if err != nil {
		writeErr(w, err)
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
	apihttp.WriteJSON(w, http.StatusOK, out)
}

func (h *handlers) handleClientGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, err := h.d.Clients.GetClient(r.Context(), a.TenantID, a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, clientToJSON(c))
}

func (h *handlers) handleClientCreate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body ClientJSON
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = ""
	c, ok := clientFromJSON(body)
	if !ok {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := h.d.Clients.CreateClient(r.Context(), a.TenantID, a, c)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: id})
}

func (h *handlers) handleClientUpdate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body ClientJSON
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = id
	c, ok := clientFromJSON(body)
	if !ok {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.Clients.UpdateDetails(r.Context(), a.TenantID, a, c); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

type statusBody struct {
	Status string `json:"status"`
}

func (h *handlers) handleClientStatus(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body statusBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	to := clientrecord.Status(body.Status)
	switch to {
	case clientrecord.StatusActive, clientrecord.StatusDischarged, clientrecord.StatusArchived:
	default:
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.Clients.SetStatus(r.Context(), a.TenantID, a, id, to); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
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
