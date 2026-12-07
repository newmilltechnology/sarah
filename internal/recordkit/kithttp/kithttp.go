// Package kithttp is a record module's staff API, under /v1/<module>.
// Handlers decode and encode only: every permission check and audit record
// is the service's. Errors carry a code, never data.
//
//	GET  /v1/<m>/schema                 the kinds and views the caller sees
//	GET  /v1/<m>/kinds/{kind}           a kind's records (parent, ref, status, q)
//	POST /v1/<m>/kinds/{kind}           a new record
//	GET  /v1/<m>/records/{id}           one record and its children
//	PUT  /v1/<m>/records/{id}           its fields, at a version
//	POST /v1/<m>/records/{id}/move      its status, at a version
//	GET  /v1/<m>/reports/{key}          one of the module's views
package kithttp

import (
	"context"
	"net/http"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/recordkit"
)

// BodyBytes is the largest request body: a record's long text fields.
const BodyBytes = 64 << 10

// Service is what the handlers call; *recordkit.Service satisfies it.
type Service interface {
	Spec() recordkit.Spec
	Schema(ctx context.Context, a authz.Actor) (recordkit.Schema, error)
	List(ctx context.Context, a authz.Actor, kind string, q recordkit.ListQuery) ([]recordkit.Record, error)
	Create(ctx context.Context, a authz.Actor, kind, parentID string, fields map[string]string) (recordkit.Record, error)
	Get(ctx context.Context, a authz.Actor, id string) (recordkit.Detail, error)
	Update(ctx context.Context, a authz.Actor, id string, version int, fields map[string]string) (recordkit.Record, error)
	Move(ctx context.Context, a authz.Actor, id string, version int, status string) (recordkit.Record, error)
	Report(ctx context.Context, a authz.Actor, key string) (recordkit.Table, error)
}

var _ Service = (*recordkit.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	base := "/v1/" + s.Spec().Module
	r := func(p string, f apihttp.Handler) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: BodyBytes}
	}
	return []apihttp.Route{
		r("GET "+base+"/schema", h.schema),
		r("GET "+base+"/kinds/{kind}", h.list),
		r("POST "+base+"/kinds/{kind}", h.create),
		r("GET "+base+"/records/{id}", h.get),
		r("PUT "+base+"/records/{id}", h.update),
		r("POST "+base+"/records/{id}/move", h.move),
		r("GET "+base+"/reports/{key}", h.report),
	}
}

type handlers struct{ s Service }

func writeErr(w http.ResponseWriter, err error) {
	if code := phiguard.ClientOf(err).Code; code == recordkit.CodeConflict {
		apihttp.WriteError(w, http.StatusConflict, code)
		return
	}
	apihttp.WriteServiceError(w, err)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !apihttp.DecodeJSON(w, r, dst, BodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return false
	}
	return true
}

func (h handlers) schema(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	s, err := h.s.Schema(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"schema": s})
}

func (h handlers) list(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	recs, err := h.s.List(r.Context(), a, r.PathValue("kind"), recordkit.ListQuery{ParentID: q.Get("parent"), RefID: q.Get("ref"),
		Status: q.Get("status"), Search: q.Get("q")})
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"records": recs})
}

type createBody struct {
	ParentID string            `json:"parent_id"`
	Fields   map[string]string `json:"fields"`
}

func (h handlers) create(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b createBody
	if !decode(w, r, &b) {
		return
	}
	rec, err := h.s.Create(r.Context(), a, r.PathValue("kind"), b.ParentID, b.Fields)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"record": rec})
}

func (h handlers) get(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	d, err := h.s.Get(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"detail": d})
}

type updateBody struct {
	Version int               `json:"version"`
	Fields  map[string]string `json:"fields"`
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
	rec, err := h.s.Update(r.Context(), a, id, b.Version, b.Fields)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

type moveBody struct {
	Version int    `json:"version"`
	Status  string `json:"status"`
}

func (h handlers) move(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b moveBody
	if !decode(w, r, &b) {
		return
	}
	rec, err := h.s.Move(r.Context(), a, id, b.Version, b.Status)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"record": rec})
}

func (h handlers) report(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	t, err := h.s.Report(r.Context(), a, r.PathValue("key"))
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"table": t})
}
