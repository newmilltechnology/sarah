// Package reporthttp is the reporting module's staff API: the reports and
// dashboards the caller may run, a run, and a CSV export. Report ids are
// not uuids, so run and export take the id in the JSON body.
package reporthttp

import (
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/reporting"
	"newmill-platform/internal/phiguard"
)

// Deps are the services behind the routes. Clock nil means time.Now.
type Deps struct {
	Reports *reporting.Service
	Clock   func() time.Time
}

type handlers struct{ d Deps }

// Routes are the reporting routes; none without the service.
func Routes(d Deps) []apihttp.Route {
	if d.Reports == nil {
		return nil
	}
	h := &handlers{d: d}
	return []apihttp.Route{
		{Pattern: "GET /v1/reports", Handler: h.handleList},
		{Pattern: "GET /v1/reports/dashboards", Handler: h.handleDashboards},
		{Pattern: "POST /v1/reports/run", Handler: h.handleRun},
		{Pattern: "POST /v1/reports/export", Handler: h.handleExport},
	}
}

type runRequest struct {
	ID     string            `json:"id"`
	Params map[string]string `json:"params"`
}

type runResponse struct {
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	Truncated bool       `json:"truncated"`
}

func (h *handlers) handleList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Reports.List(r.Context(), a)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"reports": list})
}

func (h *handlers) handleDashboards(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Reports.Dashboards(r.Context(), a)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"dashboards": list})
}

func decode(w http.ResponseWriter, r *http.Request) (runRequest, bool) {
	var req runRequest
	if !apihttp.DecodeJSON(w, r, &req, apihttp.DefaultBodyBytes) || req.ID == "" {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return runRequest{}, false
	}
	return req, true
}

func (h *handlers) handleRun(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	req, ok := decode(w, r)
	if !ok {
		return
	}
	rows, err := h.d.Reports.Run(r.Context(), a, req.ID, req.Params)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apihttp.WriteJSON(w, http.StatusOK, runResponse{Columns: rows.Columns, Rows: rows.Values, Truncated: rows.Truncated})
}

func (h *handlers) handleExport(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	req, ok := decode(w, r)
	if !ok {
		return
	}
	b, err := h.d.Reports.Export(r.Context(), a, req.ID, req.Params)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	now := time.Now
	if h.d.Clock != nil {
		now = h.d.Clock
	}
	// req.ID is a registered id here (Export refuses any other), so it is
	// "<module>.<name>" of lower-case letters, digits, '.' and '_' only.
	name := req.ID + "-" + now().UTC().Format("2006-01-02") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
