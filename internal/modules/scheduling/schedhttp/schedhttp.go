// Package schedhttp is scheduling's staff API: appointments and their
// types, for a caller who has passed MFA. It moved out of the core server
// (plan v2 step 2, 2026-11-22) so a build without scheduling has none of it.
package schedhttp

import (
	"context"
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/phiguard"
)

// BookableTypes lists a clinic's appointment types (catalogpg).
type BookableTypes interface {
	BookableTypes(ctx context.Context, tenantID string) ([]scheduling.BookableType, error)
}

// Deps are the services behind the routes. Clock nil means time.Now.
type Deps struct {
	Schedule schedapi.Appointments
	Types    BookableTypes
	Clock    func() time.Time
	// Words, when set, gives the build's words for scheduling's things
	// (the industry layer's, or the neutral ones), for GET
	// /v1/scheduling/words.
	Words func() schedapi.Words
}

type handlers struct{ d Deps }

func (h *handlers) now() time.Time {
	if h.d.Clock != nil {
		return h.d.Clock()
	}
	return time.Now()
}

// Routes are scheduling's routes; a group is left out when its service is
// not set.
func Routes(d Deps) []apihttp.Route {
	h := &handlers{d: d}
	var out []apihttp.Route
	if d.Schedule != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/appointments", Handler: h.handleApptList},
			apihttp.Route{Pattern: "POST /v1/appointments", Handler: h.handleApptBook},
			apihttp.Route{Pattern: "POST /v1/appointments/{id}/move", Handler: h.handleApptMove},
			apihttp.Route{Pattern: "POST /v1/appointments/{id}/cancel", Handler: h.handleApptCancel},
			apihttp.Route{Pattern: "POST /v1/appointments/{id}/attendance", Handler: h.handleApptAttendance})
	}
	if d.Words != nil {
		out = append(out, apihttp.Route{Pattern: "GET /v1/scheduling/words", Handler: h.handleWords})
	}
	if d.Types != nil {
		out = append(out, apihttp.Route{Pattern: "GET /v1/bookable-types", Handler: h.handleApptTypes})
	}
	return out
}

// writeErr turns a service's error into a status and a code.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, schedsvc.ErrConflict) {
		apihttp.WriteError(w, http.StatusConflict, phiguard.ErrInvalid)
		return
	}
	apihttp.WriteServiceError(w, err)
}

// --- schedule.

type apptJSON struct {
	ID          string    `json:"id"`
	ClinicianID string    `json:"staff_id"`
	ClientRef   string    `json:"customer_id"`
	TypeID      string    `json:"type_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Status      string    `json:"status"`
}

type busyJSON struct {
	ClinicianID string    `json:"staff_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

type apptListJSON struct {
	Appointments []apptJSON `json:"appointments"`
	Busy         []busyJSON `json:"busy"`
}

func apptToJSON(a scheduling.Appointment) apptJSON {
	return apptJSON{ID: a.ID, ClinicianID: a.StaffID, ClientRef: a.CustomerRef, TypeID: a.TypeID,
		Start: a.Start.UTC(), End: a.End.UTC(), Status: string(a.Status)}
}

func (h *handlers) handleApptList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	staff := q.Get("staff")
	if err1 != nil || err2 != nil || (staff != "" && !ids.IsUUID(staff)) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	full, busy, err := h.d.Schedule.List(r.Context(), a, staff, from, to)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := apptListJSON{Appointments: make([]apptJSON, 0, len(full)), Busy: make([]busyJSON, 0, len(busy))}
	for _, ap := range full {
		out.Appointments = append(out.Appointments, apptToJSON(ap))
	}
	for _, b := range busy {
		out.Busy = append(out.Busy, busyJSON{ClinicianID: b.StaffID, Start: b.Start.UTC(), End: b.End.UTC()})
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

type apptBookBody struct {
	ClinicianID string    `json:"staff_id"`
	ClientRef   string    `json:"customer_id"`
	TypeID      string    `json:"type_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

func (h *handlers) handleApptBook(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body apptBookBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := ids.NewUUID()
	if err != nil {
		apihttp.WriteError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	now := h.now().UTC()
	appt, err := h.d.Schedule.Book(r.Context(), a, scheduling.Appointment{
		ID: id, TenantID: a.TenantID, StaffID: body.ClinicianID, CustomerRef: body.ClientRef, TypeID: body.TypeID,
		Start: body.Start.UTC(), End: body.End.UTC(), Status: scheduling.Booked, Synthetic: true,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apptToJSON(appt))
}

type apptMoveBody struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (h *handlers) handleApptMove(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body apptMoveBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	appt, err := h.d.Schedule.Move(r.Context(), a, id, body.Start.UTC(), body.End.UTC())
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, apptToJSON(appt))
}

func (h *handlers) handleApptCancel(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	appt, err := h.d.Schedule.Cancel(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, apptToJSON(appt))
}

type attendanceBody struct {
	Attended bool `json:"attended"`
}

func (h *handlers) handleApptAttendance(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body attendanceBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	appt, err := h.d.Schedule.MarkAttendance(r.Context(), a, id, body.Attended)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, apptToJSON(appt))
}

type apptTypeJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Minutes int    `json:"minutes"`
}

func (h *handlers) handleApptTypes(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Types.BookableTypes(r.Context(), a.TenantID)
	if err != nil {
		apihttp.WriteError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	out := make([]apptTypeJSON, 0, len(list))
	for _, t := range list {
		out = append(out, apptTypeJSON{ID: t.ID, Name: t.Name, Minutes: int(t.Length / time.Minute)})
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

// kickRelay moves the clinic's pending care-team records into the chain,
// best effort: a record that cannot move now stays pending, shown by
// /v1/care-team/pending, and is retried on the next care-team call.

// --- words.

type wordsJSON struct {
	Staff          string `json:"staff"`
	StaffPlural    string `json:"staff_plural"`
	Customer       string `json:"customer"`
	CustomerPlural string `json:"customer_plural"`
	BookableType   string `json:"bookable_type"`
	Appointment    string `json:"appointment"`
}

// handleWords answers the build's words for scheduling's things. They are
// configuration, not data: any signed-in staff member may read them.
func (h *handlers) handleWords(w http.ResponseWriter, r *http.Request, _ authz.Actor) {
	wd := h.d.Words()
	apihttp.WriteJSON(w, http.StatusOK, wordsJSON{Staff: wd.Staff, StaffPlural: wd.StaffPlural, Customer: wd.Customer,
		CustomerPlural: wd.CustomerPlural, BookableType: wd.BookableType, Appointment: wd.Appointment})
}
