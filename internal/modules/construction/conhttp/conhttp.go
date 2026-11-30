// Package conhttp is the construction module's staff API, under
// /v1/construction. Handlers decode and encode only: every permission check
// and audit record is the service's. Errors carry a code, never data.
package conhttp

import (
	"context"
	"net/http"
	"strconv"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/construction"
	"newmill-platform/internal/phiguard"
)

// RecordBodyBytes is the body limit of a site log or a safety check: ten
// paragraph fields of up to 4000 characters each, as UTF-8 and JSON.
const RecordBodyBytes = 256 << 10

// Service is what the handlers call; *construction.Service satisfies it.
type Service interface {
	Sites(ctx context.Context, a authz.Actor) ([]construction.Site, error)
	Site(ctx context.Context, a authz.Actor, id string) (construction.Site, error)
	CreateSite(ctx context.Context, a authz.Actor, in construction.SiteInput) (construction.Site, error)
	UpdateSite(ctx context.Context, a authz.Actor, id string, in construction.SiteInput) (construction.Site, error)
	SetLeads(ctx context.Context, a authz.Actor, id string, leads []construction.Lead) (construction.Site, error)

	Logs(ctx context.Context, a authz.Actor, f construction.LogFilter) ([]construction.Log, error)
	Log(ctx context.Context, a authz.Actor, id string) (construction.Log, error)
	CreateLog(ctx context.Context, a authz.Actor, in construction.LogInput) (construction.Log, error)
	UpdateLog(ctx context.Context, a authz.Actor, id string, version int, in construction.LogInput) (construction.Log, error)
	Revisions(ctx context.Context, a authz.Actor, id string) ([]construction.Revision, error)

	Checks(ctx context.Context, a authz.Actor, siteID, from, to string) ([]construction.Check, error)
	Check(ctx context.Context, a authz.Actor, id string) (construction.Check, error)
	FileCheck(ctx context.Context, a authz.Actor, in construction.CheckInput) (construction.Check, error)
	ClearHazard(ctx context.Context, a authz.Actor, id string) (construction.Hazard, error)

	PostNote(ctx context.Context, a authz.Actor, siteID, text string) (construction.Note, error)
	RemoveNote(ctx context.Context, a authz.Actor, id string) error
	Board(ctx context.Context, a authz.Actor, siteID string) (construction.Board, error)
}

var _ Service = (*construction.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	r := func(p string, f apihttp.Handler, limit int64) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: limit}
	}
	small := int64(apihttp.DefaultBodyBytes)
	return []apihttp.Route{
		r("GET /v1/construction/lists", h.lists, small),
		r("GET /v1/construction/sites", h.sites, small),
		r("POST /v1/construction/sites", h.createSite, small),
		r("GET /v1/construction/sites/{id}", h.site, small),
		r("PUT /v1/construction/sites/{id}", h.updateSite, small),
		r("PUT /v1/construction/sites/{id}/leads", h.setLeads, small),
		r("GET /v1/construction/logs", h.logs, small),
		r("POST /v1/construction/logs", h.createLog, RecordBodyBytes),
		r("GET /v1/construction/logs/{id}", h.log, small),
		r("PUT /v1/construction/logs/{id}", h.updateLog, RecordBodyBytes),
		r("GET /v1/construction/logs/{id}/revisions", h.revisions, small),
		r("GET /v1/construction/checks", h.checks, small),
		r("POST /v1/construction/checks", h.fileCheck, RecordBodyBytes),
		r("GET /v1/construction/checks/{id}", h.check, small),
		r("POST /v1/construction/hazards/{id}/clear", h.clearHazard, small),
		r("POST /v1/construction/notes", h.postNote, small),
		r("POST /v1/construction/notes/{id}/remove", h.removeNote, small),
		r("GET /v1/construction/board", h.board, small),
	}
}

type handlers struct{ s Service }

func writeErr(w http.ResponseWriter, err error) {
	if code := phiguard.ClientOf(err).Code; code == construction.CodeConflict {
		apihttp.WriteError(w, http.StatusConflict, code)
		return
	}
	apihttp.WriteServiceError(w, err)
}

func bad(w http.ResponseWriter) { apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid) }

func decode(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if !apihttp.DecodeJSON(w, r, dst, limit) {
		bad(w)
		return false
	}
	return true
}

func answer(w http.ResponseWriter, status int, key string, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, status, map[string]any{key: v})
}

func (h handlers) lists(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	// The lists are fixed words, but only signed-in crew read the API.
	if _, err := h.s.Sites(r.Context(), a); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"lists": construction.TapLists()})
}

func (h handlers) sites(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := h.s.Sites(r.Context(), a)
	answer(w, http.StatusOK, "sites", v, err)
}

func (h handlers) site(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.s.Site(r.Context(), a, id)
	answer(w, http.StatusOK, "site", v, err)
}

func (h handlers) createSite(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in construction.SiteInput
	if !decode(w, r, &in, apihttp.DefaultBodyBytes) {
		return
	}
	v, err := h.s.CreateSite(r.Context(), a, in)
	answer(w, http.StatusCreated, "site", v, err)
}

func (h handlers) updateSite(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in construction.SiteInput
	if !decode(w, r, &in, apihttp.DefaultBodyBytes) {
		return
	}
	v, err := h.s.UpdateSite(r.Context(), a, id, in)
	answer(w, http.StatusOK, "site", v, err)
}

func (h handlers) setLeads(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b struct {
		Leads []construction.Lead `json:"leads"`
	}
	if !decode(w, r, &b, apihttp.DefaultBodyBytes) {
		return
	}
	v, err := h.s.SetLeads(r.Context(), a, id, b.Leads)
	answer(w, http.StatusOK, "site", v, err)
}

func (h handlers) logs(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	f := construction.LogFilter{SiteID: q.Get("site"), AuthorID: q.Get("author"), Status: q.Get("status"), From: q.Get("from"), To: q.Get("to")}
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			bad(w)
			return
		}
		f.Limit = n
	}
	v, err := h.s.Logs(r.Context(), a, f)
	answer(w, http.StatusOK, "logs", v, err)
}

func (h handlers) log(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.s.Log(r.Context(), a, id)
	answer(w, http.StatusOK, "log", v, err)
}

func (h handlers) createLog(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in construction.LogInput
	if !decode(w, r, &in, RecordBodyBytes) {
		return
	}
	v, err := h.s.CreateLog(r.Context(), a, in)
	answer(w, http.StatusCreated, "log", v, err)
}

type updateLogBody struct {
	Version int `json:"version"`
	construction.LogInput
}

func (h handlers) updateLog(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b updateLogBody
	if !decode(w, r, &b, RecordBodyBytes) {
		return
	}
	if b.Version < 1 {
		bad(w)
		return
	}
	v, err := h.s.UpdateLog(r.Context(), a, id, b.Version, b.LogInput)
	answer(w, http.StatusOK, "log", v, err)
}

func (h handlers) revisions(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.s.Revisions(r.Context(), a, id)
	answer(w, http.StatusOK, "revisions", v, err)
}

func (h handlers) checks(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	v, err := h.s.Checks(r.Context(), a, q.Get("site"), q.Get("from"), q.Get("to"))
	answer(w, http.StatusOK, "checks", v, err)
}

func (h handlers) check(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.s.Check(r.Context(), a, id)
	answer(w, http.StatusOK, "check", v, err)
}

func (h handlers) fileCheck(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in construction.CheckInput
	if !decode(w, r, &in, RecordBodyBytes) {
		return
	}
	v, err := h.s.FileCheck(r.Context(), a, in)
	answer(w, http.StatusCreated, "check", v, err)
}

func (h handlers) clearHazard(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.s.ClearHazard(r.Context(), a, id)
	answer(w, http.StatusOK, "hazard", v, err)
}

func (h handlers) postNote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b struct {
		SiteID string `json:"site_id"`
		Text   string `json:"text"`
	}
	if !decode(w, r, &b, apihttp.DefaultBodyBytes) {
		return
	}
	v, err := h.s.PostNote(r.Context(), a, b.SiteID, b.Text)
	answer(w, http.StatusCreated, "note", v, err)
}

func (h handlers) removeNote(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := h.s.RemoveNote(r.Context(), a, id); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) board(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	v, err := h.s.Board(r.Context(), a, r.URL.Query().Get("site"))
	answer(w, http.StatusOK, "board", v, err)
}
