// Package sthttp is the staff time module's staff API, under /v1/stafftime.
// Handlers decode and encode only: every permission check and audit record
// is the service's. Errors carry a code, never data.
package sthttp

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/stafftime"
	"newmill-platform/internal/phiguard"
)

// Service is what the handlers call; *stafftime.Service satisfies it.
type Service interface {
	ClockIn(ctx context.Context, a authz.Actor, note string) (stafftime.Punch, error)
	ClockOut(ctx context.Context, a authz.Actor, note string) (stafftime.Punch, error)
	Current(ctx context.Context, a authz.Actor) (*stafftime.Punch, error)
	Periods(ctx context.Context, a authz.Actor, around time.Time) ([]stafftime.Period, error)
	Timesheet(ctx context.Context, a authz.Actor, userID, periodStart string) (stafftime.Timesheet, error)
	Submit(ctx context.Context, a authz.Actor, periodStart string) (stafftime.Timesheet, error)
	Approve(ctx context.Context, a authz.Actor, userID, periodStart string) (stafftime.Timesheet, error)
	Reopen(ctx context.Context, a authz.Actor, userID, periodStart, reason string) (stafftime.Timesheet, error)
	Summary(ctx context.Context, a authz.Actor, periodStart string) ([]stafftime.SummaryRow, error)
	AddPunch(ctx context.Context, a authz.Actor, userID string, in, out time.Time, reason string) (stafftime.Punch, error)
	EditPunch(ctx context.Context, a authz.Actor, punchID string, in, out time.Time, reason string) (stafftime.Punch, error)
	SetPerson(ctx context.Context, a authz.Actor, userID, payrollRef string) error
	Export(ctx context.Context, a authz.Actor, periodStart string) (stafftime.Export, []byte, error)
	ExportAgain(ctx context.Context, a authz.Actor, exportID string) (stafftime.Export, []byte, error)
}

var _ Service = (*stafftime.Service)(nil)

// Routes are the module's staff routes.
func Routes(s Service) []apihttp.Route {
	h := handlers{s: s}
	r := func(p string, f apihttp.Handler) apihttp.Route {
		return apihttp.Route{Pattern: p, Handler: f, MaxBody: apihttp.DefaultBodyBytes}
	}
	return []apihttp.Route{
		r("POST /v1/stafftime/clock-in", h.clockIn),
		r("POST /v1/stafftime/clock-out", h.clockOut),
		r("GET /v1/stafftime/current", h.current),
		r("GET /v1/stafftime/periods", h.periods),
		r("GET /v1/stafftime/timesheets", h.timesheet),
		r("POST /v1/stafftime/timesheets/submit", h.submit),
		r("POST /v1/stafftime/timesheets/approve", h.approve),
		r("POST /v1/stafftime/timesheets/reopen", h.reopen),
		r("GET /v1/stafftime/summary", h.summary),
		r("POST /v1/stafftime/punches", h.addPunch),
		r("PUT /v1/stafftime/punches/{id}", h.editPunch),
		r("PUT /v1/stafftime/people/{id}", h.setPerson),
		r("POST /v1/stafftime/exports", h.export),
		r("GET /v1/stafftime/exports/{id}", h.exportAgain),
	}
}

type handlers struct{ s Service }

// writeErr answers 409 for this module's state codes, a body naming the
// users holding a period back for not_ready, and the core's mapping
// otherwise.
func writeErr(w http.ResponseWriter, err error) {
	var nr *stafftime.NotReady
	if errors.As(err, &nr) {
		apihttp.WriteJSON(w, http.StatusConflict, map[string]any{"error": stafftime.CodeNotReady, "user_ids": nr.UserIDs})
		return
	}
	switch code := phiguard.ClientOf(err).Code; code {
	case stafftime.CodeConflict, stafftime.CodeLocked, stafftime.CodeNotReady:
		apihttp.WriteError(w, http.StatusConflict, code)
	default:
		apihttp.WriteServiceError(w, err)
	}
}

func bad(w http.ResponseWriter) { apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid) }

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !apihttp.DecodeJSON(w, r, dst, apihttp.DefaultBodyBytes) {
		bad(w)
		return false
	}
	return true
}

type noteBody struct {
	Note string `json:"note"`
}

func (h handlers) clockIn(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b noteBody
	if !decodeOptional(w, r, &b) {
		return
	}
	p, err := h.s.ClockIn(r.Context(), a, b.Note)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"punch": p})
}

func (h handlers) clockOut(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b noteBody
	if !decodeOptional(w, r, &b) {
		return
	}
	p, err := h.s.ClockOut(r.Context(), a, b.Note)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"punch": p})
}

// decodeOptional accepts an empty body as {}.
func decodeOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.ContentLength == 0 && r.Header.Get("Content-Type") == "" {
		return true
	}
	return decode(w, r, dst)
}

func (h handlers) current(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	p, err := h.s.Current(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"punch": p})
}

type periodJSON struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func (h handlers) periods(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	around := time.Now()
	if v := r.URL.Query().Get("around"); v != "" {
		d, ok := stafftime.ParseDate(v)
		if !ok {
			bad(w)
			return
		}
		around = d
	}
	ps, err := h.s.Periods(r.Context(), a, around)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]periodJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, periodJSON{Start: stafftime.FormatDate(p.Start), End: stafftime.FormatDate(p.End)})
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"periods": out})
}

func (h handlers) timesheet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	ts, err := h.s.Timesheet(r.Context(), a, q.Get("user_id"), q.Get("period_start"))
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"timesheet": ts})
}

type sheetBody struct {
	UserID      string `json:"user_id"`
	PeriodStart string `json:"period_start"`
	Reason      string `json:"reason"`
}

func (h handlers) submit(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b sheetBody
	if !decode(w, r, &b) {
		return
	}
	ts, err := h.s.Submit(r.Context(), a, b.PeriodStart)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"timesheet": ts})
}

func (h handlers) approve(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b sheetBody
	if !decode(w, r, &b) {
		return
	}
	ts, err := h.s.Approve(r.Context(), a, b.UserID, b.PeriodStart)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"timesheet": ts})
}

func (h handlers) reopen(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b sheetBody
	if !decode(w, r, &b) {
		return
	}
	ts, err := h.s.Reopen(r.Context(), a, b.UserID, b.PeriodStart, b.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"timesheet": ts})
}

func (h handlers) summary(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	rows, err := h.s.Summary(r.Context(), a, r.URL.Query().Get("period_start"))
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"timesheets": rows})
}

type punchBody struct {
	UserID   string    `json:"user_id"`
	ClockIn  time.Time `json:"clock_in"`
	ClockOut time.Time `json:"clock_out"`
	Reason   string    `json:"reason"`
}

func (h handlers) addPunch(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b punchBody
	if !decode(w, r, &b) {
		return
	}
	p, err := h.s.AddPunch(r.Context(), a, b.UserID, b.ClockIn, b.ClockOut, b.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"punch": p})
}

func (h handlers) editPunch(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b struct {
		ClockIn  time.Time `json:"clock_in"`
		ClockOut time.Time `json:"clock_out"`
		Reason   string    `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	p, err := h.s.EditPunch(r.Context(), a, id, b.ClockIn, b.ClockOut, b.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"punch": p})
}

func (h handlers) setPerson(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var b struct {
		PayrollRef string `json:"payroll_ref"`
	}
	if !decode(w, r, &b) {
		return
	}
	if err := h.s.SetPerson(r.Context(), a, id, b.PayrollRef); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) export(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var b sheetBody
	if !decode(w, r, &b) {
		return
	}
	x, data, err := h.s.Export(r.Context(), a, b.PeriodStart)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeCSV(w, http.StatusCreated, x, data)
}

func (h handlers) exportAgain(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	x, data, err := h.s.ExportAgain(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeCSV(w, http.StatusOK, x, data)
}

// writeCSV sends the export file as a download. The file name holds only
// the period's dates.
func writeCSV(w http.ResponseWriter, status int, x stafftime.Export, data []byte) {
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="payroll-`+x.PeriodStart+`-to-`+x.PeriodEnd+`.csv"`)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Export-Id", x.ID)
	h.Set("X-Export-Sha256", x.SHA256)
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
