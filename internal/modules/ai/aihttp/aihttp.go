// Package aihttp is the ai module's staff API: the actions the caller may
// ask for, a request, a suggestion, and the person's decision on it. No
// route takes content: a request names an action and a record by id, and
// the owning module reads the record itself, as the caller.
//
// Errors are codes only. A route that is unknown or forbidden answers 404
// not_found; limit and busy answer 429; unavailable answers 503.
package aihttp

import (
	"net/http"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/phiguard"
)

// Deps are the services behind the routes. AI nil means the module could
// not build its service: every route answers 503 unavailable.
type Deps struct {
	AI *ai.Service
}

type handlers struct{ d Deps }

// Routes are the ai routes, with the default body limit.
func Routes(d Deps) []apihttp.Route {
	h := &handlers{d: d}
	return []apihttp.Route{
		{Pattern: "GET /v1/ai/actions", Handler: h.handleActions},
		{Pattern: "POST /v1/ai/suggestions", Handler: h.handleRequest},
		{Pattern: "GET /v1/ai/suggestions/{id}", Handler: h.handleGet},
		{Pattern: "POST /v1/ai/suggestions/{id}/decision", Handler: h.handleDecide},
	}
}

// StatusOf is the HTTP status of a code.
func StatusOf(code phiguard.Code) (int, phiguard.Code) {
	switch code {
	case phiguard.ErrNotFound, phiguard.ErrForbidden:
		return http.StatusNotFound, phiguard.ErrNotFound
	case phiguard.ErrUnauthenticated:
		return http.StatusUnauthorized, code
	case phiguard.ErrInvalid:
		return http.StatusBadRequest, code
	case ai.CodeLimit, ai.CodeBusy:
		return http.StatusTooManyRequests, code
	case ai.CodeUnavailable:
		return http.StatusServiceUnavailable, code
	case ai.CodeTooLarge:
		return http.StatusRequestEntityTooLarge, code
	case ai.CodeClass:
		return http.StatusUnprocessableEntity, code
	}
	return http.StatusInternalServerError, phiguard.ErrInternal
}

func writeErr(w http.ResponseWriter, err error) {
	status, code := StatusOf(phiguard.ClientOf(err).Code)
	apihttp.WriteError(w, status, code)
}

func (h *handlers) ready(w http.ResponseWriter) bool {
	if h.d.AI == nil {
		apihttp.WriteError(w, http.StatusServiceUnavailable, ai.CodeUnavailable)
		return false
	}
	return true
}

// suggestionRoute answers 503 when no backend is configured.
func (h *handlers) suggestionRoute(w http.ResponseWriter) bool {
	if !h.ready(w) {
		return false
	}
	if !h.d.AI.Available() {
		apihttp.WriteError(w, http.StatusServiceUnavailable, ai.CodeUnavailable)
		return false
	}
	return true
}

type actionsResponse struct {
	Available bool            `json:"available"`
	Actions   []ai.ActionInfo `json:"actions"`
}

func (h *handlers) handleActions(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	if !h.ready(w) {
		return
	}
	module := r.URL.Query().Get("module")
	if len(module) > 31 {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	avail, list, err := h.d.AI.Actions(r.Context(), a, module)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apihttp.WriteJSON(w, http.StatusOK, actionsResponse{Available: avail, Actions: list})
}

type requestBody struct {
	ActionID  string `json:"action_id"`
	SubjectID string `json:"subject_id"`
}

type suggestionResponse struct {
	Suggestion ai.Suggestion `json:"suggestion"`
}

func (h *handlers) handleRequest(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	if !h.suggestionRoute(w) {
		return
	}
	var req requestBody
	if !apihttp.DecodeJSON(w, r, &req, apihttp.DefaultBodyBytes) || req.ActionID == "" || req.SubjectID == "" {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	s, err := h.d.AI.Request(r.Context(), a, req.ActionID, req.SubjectID)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apihttp.WriteJSON(w, http.StatusAccepted, suggestionResponse{Suggestion: s})
}

func (h *handlers) handleGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	if !h.suggestionRoute(w) {
		return
	}
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	s, err := h.d.AI.Get(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apihttp.WriteJSON(w, http.StatusOK, suggestionResponse{Suggestion: s})
}

type decisionBody struct {
	Decision string `json:"decision"`
}

func (h *handlers) handleDecide(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	if !h.suggestionRoute(w) {
		return
	}
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var req decisionBody
	if !apihttp.DecodeJSON(w, r, &req, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.AI.Decide(r.Context(), a, id, req.Decision); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}
