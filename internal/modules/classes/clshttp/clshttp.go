// Package clshttp is classes' staff API, under /v1/classes. Handlers
// decode and encode only: every permission check and audit record is the
// service's. Errors carry a code, never data. The customer-facing methods
// (a guardian booking a child's seat) have no route here: core wires them
// to the portal and the phone's customer door with the signed-in
// customer.
package clshttp

import (
	"context"
	"net/http"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	cls "newmill-platform/internal/modules/classes"
	"newmill-platform/internal/phiguard"
)

// Service is what the handlers call; *classes.Service satisfies it.
type Service interface {
	CreateClass(ctx context.Context, a authz.Actor, in cls.ClassInput) (cls.Class, error)
	UpdateClass(ctx context.Context, a authz.Actor, id string, version int, in cls.ClassInput) (cls.Class, error)
	Classes(ctx context.Context, a authz.Actor) ([]cls.Class, error)
	Class(ctx context.Context, a authz.Actor, id string) (cls.Class, error)
	Schedule(ctx context.Context, a authz.Actor, classID string, in cls.ScheduleInput) ([]cls.Session, error)
	Enrol(ctx context.Context, a authz.Actor, classID, attendeeID string) ([]cls.Seat, error)
	Sessions(ctx context.Context, a authz.Actor, from, to string) ([]cls.Session, error)
	Teaching(ctx context.Context, a authz.Actor, day string) ([]cls.Session, error)
	Roster(ctx context.Context, a authz.Actor, sessionID string) (cls.Roster, error)
	CancelSession(ctx context.Context, a authz.Actor, id string, version int) (cls.Session, error)
	Book(ctx context.Context, a authz.Actor, sessionID, attendeeID string) (cls.Seat, error)
	Fill(ctx context.Context, a authz.Actor, sessionID string) ([]cls.Seat, error)
	CancelSeat(ctx context.Context, a authz.Actor, id string, version int) (cls.Cancelled, error)
	Mark(ctx context.Context, a authz.Actor, seatID string, version int, status string) (cls.Seat, error)
}

var _ Service = (*cls.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	r := func(p string, f apihttp.Handler) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: apihttp.DefaultBodyBytes}
	}
	return []apihttp.Route{
		r("GET /v1/classes/classes", h.classes),
		r("POST /v1/classes/classes", h.createClass),
		r("GET /v1/classes/classes/{id}", h.class),
		r("PUT /v1/classes/classes/{id}", h.updateClass),
		r("POST /v1/classes/classes/{id}/schedule", h.schedule),
		r("POST /v1/classes/classes/{id}/enrol", h.enrol),
		r("GET /v1/classes/sessions", h.sessions),
		r("GET /v1/classes/teaching", h.teaching),
		r("GET /v1/classes/sessions/{id}", h.roster),
		r("POST /v1/classes/sessions/{id}/cancel", h.cancelSession),
		r("POST /v1/classes/sessions/{id}/book", h.book),
		r("POST /v1/classes/sessions/{id}/fill", h.fill),
		r("POST /v1/classes/seats/{id}/cancel", h.cancelSeat),
		r("POST /v1/classes/seats/{id}/mark", h.mark),
	}
}

type handlers struct{ s Service }

func answer(w http.ResponseWriter, v any, err error) {
	if err != nil {
		if code := phiguard.ClientOf(err).Code; code == cls.CodeConflict || code == cls.CodeNotEligible {
			apihttp.WriteError(w, http.StatusConflict, code)
			return
		}
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, v)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !apihttp.DecodeJSON(w, r, dst, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return false
	}
	return true
}

func (h handlers) classes(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.s.Classes(r.Context(), a)
	answer(w, map[string]any{"classes": list}, err)
}

func (h handlers) createClass(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in cls.ClassInput
	if !decode(w, r, &in) {
		return
	}
	c, err := h.s.CreateClass(r.Context(), a, in)
	answer(w, c, err)
}

func (h handlers) class(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, err := h.s.Class(r.Context(), a, id)
	answer(w, c, err)
}

type classBody struct {
	Version int `json:"version"`
	cls.ClassInput
}

func (h handlers) updateClass(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in classBody
	if !decode(w, r, &in) {
		return
	}
	c, err := h.s.UpdateClass(r.Context(), a, id, in.Version, in.ClassInput)
	answer(w, c, err)
}

func (h handlers) schedule(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in cls.ScheduleInput
	if !decode(w, r, &in) {
		return
	}
	list, err := h.s.Schedule(r.Context(), a, id, in)
	answer(w, map[string]any{"sessions": list}, err)
}

type attendeeBody struct {
	AttendeeID string `json:"attendee_id"`
}

func (h handlers) enrol(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in attendeeBody
	if !decode(w, r, &in) {
		return
	}
	seats, err := h.s.Enrol(r.Context(), a, id, in.AttendeeID)
	answer(w, map[string]any{"seats": seats}, err)
}

func (h handlers) sessions(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	list, err := h.s.Sessions(r.Context(), a, q.Get("from"), q.Get("to"))
	answer(w, map[string]any{"sessions": list}, err)
}

func (h handlers) teaching(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.s.Teaching(r.Context(), a, r.URL.Query().Get("day"))
	answer(w, map[string]any{"sessions": list}, err)
}

func (h handlers) roster(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	ro, err := h.s.Roster(r.Context(), a, id)
	answer(w, ro, err)
}

type versionBody struct {
	Version int `json:"version"`
}

func (h handlers) cancelSession(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in versionBody
	if !decode(w, r, &in) {
		return
	}
	ss, err := h.s.CancelSession(r.Context(), a, id, in.Version)
	answer(w, ss, err)
}

func (h handlers) book(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in attendeeBody
	if !decode(w, r, &in) {
		return
	}
	st, err := h.s.Book(r.Context(), a, id, in.AttendeeID)
	answer(w, st, err)
}

func (h handlers) fill(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	seats, err := h.s.Fill(r.Context(), a, id)
	answer(w, map[string]any{"seats": seats}, err)
}

func (h handlers) cancelSeat(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in versionBody
	if !decode(w, r, &in) {
		return
	}
	c, err := h.s.CancelSeat(r.Context(), a, id, in.Version)
	answer(w, c, err)
}

type markBody struct {
	Version int    `json:"version"`
	Status  string `json:"status"`
}

func (h handlers) mark(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in markBody
	if !decode(w, r, &in) {
		return
	}
	st, err := h.s.Mark(r.Context(), a, id, in.Version, in.Status)
	answer(w, st, err)
}
