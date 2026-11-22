package portalwire

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/availability"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/switches"
)

type policies struct{}

func (policies) Policy(_ context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, Switches: switches.Defaults()}}, nil
}

type lister []users.User

func (l lister) ListByTenant(_ context.Context, tenantID string) ([]users.User, error) {
	var out []users.User
	for _, u := range l {
		if u.TenantID == tenantID {
			out = append(out, u)
		}
	}
	return out, nil
}

type catalog struct {
	zones map[string]string
	types []scheduling.AppointmentType
}

func (c catalog) ScheduleFor(_ context.Context, tenantID, staffID string) (scheduling.Schedule, bool, error) {
	z, ok := c.zones[staffID]
	return scheduling.Schedule{TenantID: tenantID, ClinicianID: staffID, TimeZone: z}, ok, nil
}

func (c catalog) AppointmentTypes(context.Context, string) ([]scheduling.AppointmentType, error) {
	return c.types, nil
}

// grid offers every OpeningStep-aligned slot of the length asked in
// [from, to), on the hour only.
type grid struct{}

func (grid) Free(_ context.Context, _, _ string, _ *time.Location, from, to time.Time, length, _ time.Duration) ([]availability.Interval, error) {
	var out []availability.Interval
	for t := from.Truncate(time.Hour).Add(time.Hour); !t.Add(length).After(to); t = t.Add(time.Hour) {
		out = append(out, availability.Interval{Start: t, End: t.Add(length)})
	}
	return out, nil
}

func TestOpeningsSource(t *testing.T) {
	tenant := portalfixtures.NewID()
	clin, off, noSched, desk := portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID(), portalfixtures.NewID()
	gone := time.Now()
	typeID := portalfixtures.NewID()
	o := Openings{
		Staff: lister{
			{ID: clin, TenantID: tenant, DisplayName: "SYNTH Staff A", Role: authz.RoleClinician},
			{ID: off, TenantID: tenant, DisplayName: "SYNTH Staff Off", Role: authz.RoleClinician, DisabledAt: &gone},
			{ID: noSched, TenantID: tenant, DisplayName: "SYNTH Staff NoSched", Role: authz.RoleClinician},
			{ID: desk, TenantID: tenant, DisplayName: "SYNTH Desk", Role: authz.RoleFrontDesk},
		},
		Catalog: catalog{zones: map[string]string{clin: "UTC", off: "UTC", desk: "UTC"},
			types: []scheduling.AppointmentType{{ID: typeID, TenantID: tenant, Name: "SYNTH Intake", Length: 50 * time.Minute}}},
		Slots: grid{},
	}
	from := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	list, err := o.Openings(context.Background(), tenant, from, from.Add(150*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("%d openings", len(list))
	}
	for _, op := range list {
		if op.StaffID != clin || op.TypeID != typeID || op.Start.Before(from) || !op.Start.Before(from.Add(150*time.Minute)) || op.Location == nil {
			t.Fatal("opening from a staff member who should not offer one, or outside the window")
		}
	}
	// The last opening starts inside the window and ends past it.
	if !list[1].End.After(from.Add(150 * time.Minute)) {
		t.Fatal("a slot that starts in the window was dropped")
	}
	big := Openings{Staff: o.Staff, Catalog: o.Catalog, Slots: grid{}}
	many, _ := big.Openings(context.Background(), tenant, from, from.Add(10*24*time.Hour))
	if len(many) != MaxOpenings {
		t.Fatalf("cap: %d", len(many))
	}
	if _, err := (Openings{}).Openings(context.Background(), tenant, from, from); err == nil {
		t.Fatal("empty source answered")
	}
}

// bookingWorld is the test world with self-booking on and a real
// Scheduling service in memory behind the Booker.
func bookingWorld(t *testing.T) (*world, *schedsvc.MemoryStore) {
	t.Helper()
	appts := schedsvc.NewMemoryStore()
	w := newWorldWith(t, func(w *world, in *Inputs) {
		sched, err := schedsvc.New(appts, policies{}, audit.NewWriter(audit.NewMemoryStore()), w.fake, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		in.Booker = Booker{Schedule: sched}
		_ = w.set.Set(context.Background(), w.tenant, portal.SettingSelfBooking, "true", w.admin.UserID, time.Now())
	})
	return w, appts
}

func (w *world) request(start time.Time) portal.BookingRequest {
	w.t.Helper()
	b, err := w.built.Service.RequestBooking(context.Background(), w.tenant, portal.BookingRequest{
		StaffID: w.onTeam.UserID, AppointmentTypeID: portalfixtures.NewID(), Start: start, End: start.Add(50 * time.Minute),
		RequesterName: "SYNTH Requester", RequesterContact: "SYNTH-requester@example.invalid",
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func TestBookingRoutes(t *testing.T) {
	w, appts := bookingWorld(t)
	start := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Hour)
	first := w.request(start)
	second := w.request(start.Add(10 * time.Minute)) // overlaps the first

	for name, c := range map[string]struct {
		a    authz.Actor
		want int
	}{"admin": {w.admin, 200}, "front desk": {w.desk, 200}, "clinician": {w.onTeam, 403}} {
		rec := w.call(c.a, http.MethodGet, "/v1/portal/booking-requests?status=pending", nil)
		status(t, rec, c.want, "list "+name)
		if rec.Code == 200 && !strings.Contains(rec.Body.String(), "SYNTH Requester") {
			t.Errorf("list %s lacks the requester", name)
		}
	}
	status(t, w.call(w.desk, http.MethodGet, "/v1/portal/booking-requests?status=SYNTH", nil), 400, "bad status")

	confirm := func(a authz.Actor, id, customer string) *httpRec {
		rec := w.call(a, http.MethodPost, "/v1/portal/booking-requests/"+id+"/confirm", map[string]string{"customer_id": customer})
		return &httpRec{rec.Code, rec.Body.String()}
	}
	if r := confirm(w.onTeam, first.ID, w.client); r.code != 403 {
		t.Fatalf("clinician confirm: %d", r.code)
	}
	if r := confirm(w.desk, first.ID, w.other); r.code != 400 {
		t.Fatalf("unbookable customer: %d", r.code)
	}
	r := confirm(w.desk, first.ID, w.client)
	if r.code != 200 {
		t.Fatalf("confirm: %d %s", r.code, r.body)
	}
	var out struct {
		Status        string `json:"status"`
		AppointmentID string `json:"appointment_id"`
	}
	_ = json.Unmarshal([]byte(r.body), &out)
	if out.Status != portal.StatusConfirmed || out.AppointmentID == "" {
		t.Fatal("confirm answer")
	}
	booked, _ := appts.ListForClinician(context.Background(), w.tenant, w.onTeam.UserID, start.Add(-time.Hour), start.Add(2*time.Hour))
	if len(booked) != 1 || booked[0].ID != out.AppointmentID || booked[0].ClientRef != w.client || !booked[0].Synthetic {
		t.Fatal("appointment not booked through Scheduling")
	}
	if r := confirm(w.desk, first.ID, w.client); r.code != 409 {
		t.Fatalf("confirm twice: %d", r.code)
	}
	// The overlapping request's slot is gone: 409, and it stays pending.
	if r := confirm(w.desk, second.ID, w.client); r.code != 409 || strings.Contains(r.body, "SYNTH") {
		t.Fatalf("slot gone: %d %s", r.code, r.body)
	}
	got, _ := w.built.Service.BookingRequests(context.Background(), w.admin, portal.StatusPending)
	if len(got) != 1 || got[0].ID != second.ID {
		t.Fatal("the refused request did not stay pending")
	}
	status(t, w.call(w.onTeam, http.MethodPost, "/v1/portal/booking-requests/"+second.ID+"/decline", nil), 403, "clinician decline")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/booking-requests/"+second.ID+"/decline", nil), 204, "decline")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/booking-requests/"+second.ID+"/decline", nil), 409, "decline twice")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/booking-requests/"+portalfixtures.NewID()+"/decline", nil), 404, "unknown request")
	status(t, w.call(w.desk, http.MethodPost, "/v1/portal/booking-requests/"+second.ID+"/confirm", "{"), 400, "bad json")
}

type httpRec struct {
	code int
	body string
}

func TestBookerMapsErrors(t *testing.T) {
	w, _ := bookingWorld(t)
	ctx := context.Background()
	b := Booker{}
	if err := b.Book(ctx, w.desk, portal.BookingRequest{}, w.client, portalfixtures.NewID()); err != portal.ErrInternal {
		t.Fatal("no schedule service")
	}
}
