// Package swimhttp is the swim lessons module's staff API, under /v1/swim.
// Handlers decode and encode only: every permission check and audit record
// is the service's. Errors carry a code, never data.
//
// The guardian's report is not served here: it is for the customer portal
// and the phone's customer door, which core wires to the service's
// GuardianReport once a signed-in customer reaches them.
package swimhttp

import (
	"context"
	"net/http"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/swim"
	"newmill-platform/internal/phiguard"
)

// Service is what the handlers call; *swim.Service satisfies it.
type Service interface {
	Programme(ctx context.Context, a authz.Actor) (swim.Programme, error)
	SaveProgramme(ctx context.Context, a authz.Actor, version int, levels []swim.Level) (swim.Programme, error)
	SaveSwimmer(ctx context.Context, a authz.Actor, in swim.SwimmerInput) (swim.Swimmer, error)
	Swimmers(ctx context.Context, a authz.Actor) ([]swim.Swimmer, error)
	Progress(ctx context.Context, a authz.Actor, customerID string) (swim.Progress, error)
	AddMark(ctx context.Context, a authz.Actor, customerID string, in swim.MarkInput) (swim.Mark, error)
	MoveUp(ctx context.Context, a authz.Actor, customerID string, version int) (swim.Swimmer, error)
}

var _ Service = (*swim.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	r := func(p string, f apihttp.Handler) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: apihttp.DefaultBodyBytes}
	}
	return []apihttp.Route{
		r("GET /v1/swim/programme", h.programme),
		r("PUT /v1/swim/programme", h.saveProgramme),
		r("GET /v1/swim/swimmers", h.swimmers),
		r("POST /v1/swim/swimmers", h.saveSwimmer),
		r("GET /v1/swim/swimmers/{id}", h.progress),
		r("POST /v1/swim/swimmers/{id}/marks", h.mark),
		r("POST /v1/swim/swimmers/{id}/move-up", h.moveUp),
	}
}

type handlers struct{ s Service }

func writeErr(w http.ResponseWriter, err error) {
	switch code := phiguard.ClientOf(err).Code; code {
	case swim.CodeConflict, swim.CodeNotReady:
		apihttp.WriteError(w, http.StatusConflict, code)
	default:
		apihttp.WriteServiceError(w, err)
	}
}

func answer(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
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

func (h handlers) programme(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	p, err := h.s.Programme(r.Context(), a)
	answer(w, p, err)
}

type programmeBody struct {
	Version int          `json:"version"`
	Levels  []swim.Level `json:"levels"`
}

func (h handlers) saveProgramme(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b programmeBody
	if !decode(w, r, &b) {
		return
	}
	p, err := h.s.SaveProgramme(r.Context(), a, b.Version, b.Levels)
	answer(w, p, err)
}

func (h handlers) saveSwimmer(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in swim.SwimmerInput
	if !decode(w, r, &in) {
		return
	}
	sw, err := h.s.SaveSwimmer(r.Context(), a, in)
	answer(w, sw, err)
}

func (h handlers) progress(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	p, err := h.s.Progress(r.Context(), a, id)
	answer(w, p, err)
}

func (h handlers) mark(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in swim.MarkInput
	if !decode(w, r, &in) {
		return
	}
	m, err := h.s.AddMark(r.Context(), a, id, in)
	answer(w, m, err)
}

type versionBody struct {
	Version int `json:"version"`
}

func (h handlers) moveUp(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b versionBody
	if !decode(w, r, &b) {
		return
	}
	sw, err := h.s.MoveUp(r.Context(), a, id, b.Version)
	answer(w, sw, err)
}

func (h handlers) swimmers(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.s.Swimmers(r.Context(), a)
	answer(w, map[string]any{"swimmers": list}, err)
}
