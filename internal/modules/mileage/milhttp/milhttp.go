// Package milhttp is the mileage module's staff API, under /v1/mileage.
// Handlers decode and encode only: every permission check and audit record
// is the service's. Errors carry a code, never data.
package milhttp

import (
	"context"
	"net/http"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/mileage"
	"newmill-platform/internal/phiguard"
)

// Service is what the handlers call; *mileage.Service satisfies it.
type Service interface {
	AddTrip(ctx context.Context, a authz.Actor, in mileage.TripInput) (mileage.Trip, error)
	UpdateTrip(ctx context.Context, a authz.Actor, id string, version int, in mileage.TripInput) (mileage.Trip, error)
	VoidTrip(ctx context.Context, a authz.Actor, id string, version int) (mileage.Trip, error)
	MyPeriod(ctx context.Context, a authz.Actor, periodStart string) (mileage.PeriodView, error)
	Summary(ctx context.Context, a authz.Actor, periodStart string) (mileage.Period, []mileage.PersonSummary, error)
	MarkPaid(ctx context.Context, a authz.Actor, userID, periodStart string) (int, error)
	Export(ctx context.Context, a authz.Actor, periodStart string) ([]byte, error)
}

var _ Service = (*mileage.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	r := func(p string, f apihttp.Handler) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: apihttp.DefaultBodyBytes}
	}
	return []apihttp.Route{
		r("GET /v1/mileage/purposes", h.purposes),
		r("POST /v1/mileage/trips", h.add),
		r("PUT /v1/mileage/trips/{id}", h.update),
		r("POST /v1/mileage/trips/{id}/void", h.void),
		r("GET /v1/mileage/mine", h.mine),
		r("GET /v1/mileage/summary", h.summary),
		r("POST /v1/mileage/paid", h.paid),
		r("GET /v1/mileage/export", h.export),
	}
}

type handlers struct{ s Service }

func writeErr(w http.ResponseWriter, err error) {
	if code := phiguard.ClientOf(err).Code; code == mileage.CodeConflict {
		apihttp.WriteError(w, http.StatusConflict, code)
		return
	}
	apihttp.WriteServiceError(w, err)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !apihttp.DecodeJSON(w, r, dst, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return false
	}
	return true
}

func (h handlers) purposes(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	// Fixed words, but only staff who may log trips read the API.
	if _, err := h.s.MyPeriod(r.Context(), a, ""); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"purposes": mileage.Purposes})
}

func (h handlers) add(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in mileage.TripInput
	if !decode(w, r, &in) {
		return
	}
	t, err := h.s.AddTrip(r.Context(), a, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"trip": t})
}

type updateBody struct {
	Version int `json:"version"`
	mileage.TripInput
}

func (h handlers) update(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b updateBody
	if !decode(w, r, &b) {
		return
	}
	t, err := h.s.UpdateTrip(r.Context(), a, id, b.Version, b.TripInput)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"trip": t})
}

func (h handlers) void(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Version int `json:"version"`
	}
	if !decode(w, r, &b) {
		return
	}
	t, err := h.s.VoidTrip(r.Context(), a, id, b.Version)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"trip": t})
}

func (h handlers) mine(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := h.s.MyPeriod(r.Context(), a, r.URL.Query().Get("period"))
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"view": v})
}

func (h handlers) summary(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	p, people, err := h.s.Summary(r.Context(), a, r.URL.Query().Get("period"))
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"period": p, "people": people})
}

func (h handlers) paid(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b struct {
		UserID string `json:"user_id"`
		Period string `json:"period"`
	}
	if !decode(w, r, &b) {
		return
	}
	n, err := h.s.MarkPaid(r.Context(), a, b.UserID, b.Period)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"paid": n})
}

func (h handlers) export(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	b, err := h.s.Export(r.Context(), a, r.URL.Query().Get("period"))
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="mileage.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
