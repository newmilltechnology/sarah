package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/modules/clinical/clinicalhttp"
	"newmill-platform/internal/modules/clinical/clinicallayer"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/customers/custhttp"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/schedhttp"
	"newmill-platform/internal/modules/scheduling/schedsvc"
	"newmill-platform/internal/tenants"
)

// dataPolicies is a policy source over the fixture's tenants and the care
// team's memory store: only activated memberships count, as pgpolicy reads.
type dataPolicies struct {
	tenants *tenants.MemoryStore
	team    *careteam.MemoryStore
}

type memTeam struct{ team *careteam.MemoryStore }

func (m memTeam) OnCareTeam(tenantID, clinicianID, clientRef string) bool {
	list, err := m.team.ListActiveForClient(context.Background(), tenantID, clientRef)
	if err != nil {
		return false
	}
	for _, x := range list {
		if x.ClinicianID == clinicianID && x.ActivatedAt != nil {
			return true
		}
	}
	return false
}

func (p dataPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	t, err := p.tenants.Get(ctx, tenantID)
	if err != nil {
		return authz.Policy{}, err
	}
	return authz.Policy{Tenant: t, CareTeam: memTeam{p.team}}, nil
}

type types struct{ id string }

func (t types) BookableTypes(ctx context.Context, tenantID string) ([]scheduling.BookableType, error) {
	return []scheduling.BookableType{{ID: t.id, TenantID: tenantID, Name: "SYNTH session", Length: 50 * time.Minute}}, nil
}

const synthTypeID = "99999999-0000-4000-8000-0000000000e1"

func newDataFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	log := f.auditStore.(*audit.MemoryStore)
	writer := audit.NewWriter(log)
	team := careteam.NewMemoryStoreWithChain(log)
	pol := dataPolicies{tenants: f.tenants, team: team}
	clients, err := custsvc.New(custsvc.NewMemoryStore(), pol, writer)
	if err != nil {
		t.Fatal(err)
	}
	// The clinical layer over the customers base, as serverwire registers it.
	if err := clinicallayer.Register(clients.Registry(), func(tenantID, userID, customerID string) bool {
		p, err := pol.Policy(context.Background(), tenantID)
		return err == nil && p.CareTeam != nil && p.CareTeam.OnCareTeam(tenantID, userID, customerID)
	}); err != nil {
		t.Fatal(err)
	}
	ns, err := notes.NewService(notes.NewMemoryStore(), pol, writer, f.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	ns.WithCustomers(clients)
	cts, err := careteam.NewService(team, writer, "server")
	if err != nil {
		t.Fatal(err)
	}
	sched, err := schedsvc.New(schedsvc.NewMemoryStore(), pol, writer, clients, f.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	// The client record and scheduling are modules: their routes come in
	// as module routes, as serverwire mounts them.
	relay := audit.NewRelay(team)
	var routes []ModuleRoute
	for _, r := range append(append(custhttp.Routes(custhttp.Deps{Customers: clients}),
		clinicalhttp.Routes(clinicalhttp.Deps{Notes: ns, CareTeam: cts,
			Kick: func(tenantID string) { _, _ = relay.Run(context.Background(), tenantID) }})...),
		schedhttp.Routes(schedhttp.Deps{Schedule: sched, Types: types{synthTypeID}, Clock: f.clock.Now})...) {
		routes = append(routes, ModuleRoute{Pattern: r.Pattern, Handler: r.Handler, MaxBody: r.MaxBody})
	}
	f.handler = New(Deps{
		Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now), Audit: writer,
		Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now,
		Log:   slog.New(slog.NewTextHandler(f.logBuf, nil)),
		Data:  DataDeps{Modules: routes},
		Relay: relay,
	})
	return f
}

func call(t *testing.T, f *fixture, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	ct := ""
	if body != nil {
		raw, _ = json.Marshal(body)
		ct = "application/json"
	}
	return do(f.handler, method, path, raw, ct, token)
}

func idOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", rec.Body.String())
	}
	return v.ID
}

func TestDataRoutesEndToEnd(t *testing.T) {
	f := newDataFixture(t)
	admin := loginVerified(t, f, tenantID, adminEmail)
	f.clock.Add(31 * time.Second)
	clin := loginVerified(t, f, tenantID, email)

	// Staff names the clinic's users, nothing more.
	rec := call(t, f, http.MethodGet, "/v1/staff", clin, nil)
	assertStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "@") || !strings.Contains(rec.Body.String(), "Synth Base") {
		t.Fatalf("staff = %s", rec.Body.String())
	}

	// The admin creates a client and reads it back.
	rec = call(t, f, http.MethodPost, "/v1/customers", admin, custhttp.CustomerJSON{LegalName: "SYNTH Alder", PreferredName: "SYNTH Al",
		DateOfBirth: "1990-04-02", Email: "synth.alder@example.invalid", ReminderChannels: []string{"email"}})
	assertStatus(t, rec, http.StatusCreated)
	clientID := idOf(t, rec)
	rec = call(t, f, http.MethodGet, "/v1/customers/"+clientID, admin, nil)
	assertStatus(t, rec, http.StatusOK)
	var got custhttp.CustomerJSON
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.LegalName != "SYNTH Alder" || got.DateOfBirth != "1990-04-02" || !got.Synthetic || got.Status != "active" {
		t.Fatalf("client = %+v", got)
	}
	got.City = "SYNTH City"
	assertStatus(t, call(t, f, http.MethodPost, "/v1/customers/"+clientID, admin, got), http.StatusNoContent)
	rec = call(t, f, http.MethodGet, "/v1/customers", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), clientID) {
		t.Fatalf("client list = %s", rec.Body.String())
	}

	// Off the care team, the clinician sees nothing and may write no note.
	assertStatus(t, call(t, f, http.MethodGet, "/v1/customers/"+clientID, clin, nil), http.StatusNotFound)
	note := map[string]string{"kind": "session", "session_date": "2026-11-19", "body": "SYNTH note body"}
	assertStatus(t, call(t, f, http.MethodPost, "/v1/customers/"+clientID+"/notes", clin, note), http.StatusForbidden)

	// The admin puts the clinician on the team; the relay activates it.
	rec = call(t, f, http.MethodPost, "/v1/customers/"+clientID+"/care-team", admin, map[string]string{"clinician_id": userID})
	assertStatus(t, rec, http.StatusCreated)
	memberID := idOf(t, rec)
	rec = call(t, f, http.MethodGet, "/v1/care-team/pending", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("pending after relay = %s", rec.Body.String())
	}

	// Now the clinician reads the chart and writes a note; the admin reads it.
	assertStatus(t, call(t, f, http.MethodGet, "/v1/customers/"+clientID, clin, nil), http.StatusOK)
	rec = call(t, f, http.MethodPost, "/v1/customers/"+clientID+"/notes", clin, note)
	assertStatus(t, rec, http.StatusCreated)
	rec = call(t, f, http.MethodGet, "/v1/customers/"+clientID+"/notes", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "SYNTH note body") {
		t.Fatalf("notes = %s", rec.Body.String())
	}

	// Book, list, move, cancel.
	start := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)
	rec = call(t, f, http.MethodPost, "/v1/appointments", admin, map[string]any{"clinician_id": userID, "client_id": clientID,
		"type_id": synthTypeID, "start": start, "end": start.Add(50 * time.Minute)})
	assertStatus(t, rec, http.StatusCreated)
	apptID := idOf(t, rec)
	rec = call(t, f, http.MethodPost, "/v1/appointments", admin, map[string]any{"clinician_id": userID, "client_id": clientID,
		"type_id": synthTypeID, "start": start.Add(30 * time.Minute), "end": start.Add(80 * time.Minute)})
	assertStatus(t, rec, http.StatusConflict)
	day := "/v1/appointments?from=2026-11-20T00:00:00Z&to=2026-11-21T00:00:00Z"
	rec = call(t, f, http.MethodGet, day, clin, nil)
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), apptID) {
		t.Fatalf("day = %s", rec.Body.String())
	}
	assertStatus(t, call(t, f, http.MethodPost, "/v1/appointments/"+apptID+"/move", admin,
		map[string]any{"start": start.Add(time.Hour), "end": start.Add(110 * time.Minute)}), http.StatusOK)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/appointments/"+apptID+"/cancel", admin, nil), http.StatusOK)
	rec = call(t, f, http.MethodGet, "/v1/appointment-types", clin, nil)
	assertStatus(t, rec, http.StatusOK)

	// Ending the membership takes the clinician off at once.
	assertStatus(t, call(t, f, http.MethodPost, "/v1/care-team/end", admin, map[string]string{"member_id": memberID}), http.StatusNoContent)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/customers/"+clientID, clin, nil), http.StatusNotFound)

	// Every change landed in the audit chain, which verifies.
	events := auditOf(t, f)
	for _, want := range []string{"customers.create", "customers.update", "care_team.add", "care_team.end",
		"client_note.write", "scheduling.appointment.book", "scheduling.appointment.move", "scheduling.appointment.cancel"} {
		found := false
		for _, e := range events {
			if strings.HasPrefix(e.Action, want) {
				found = true
			}
			if strings.Contains(e.ObjectID+e.Source+e.Action, "SYNTH") {
				t.Fatalf("record content reached the audit chain: %+v", e)
			}
		}
		if !found {
			t.Errorf("no %s event in the chain: %v", want, actions(events))
		}
	}
}

func TestDataRoutesNeedAVerifiedSession(t *testing.T) {
	f := newDataFixture(t)
	pre := tokenFrom(login(f, email, f.password, tenantID))
	for _, path := range []string{"/v1/customers", "/v1/staff", "/v1/care-team/pending", "/v1/appointment-types"} {
		assertStatus(t, call(t, f, http.MethodGet, path, pre, nil), http.StatusUnauthorized)
		assertStatus(t, call(t, f, http.MethodGet, path, "", nil), http.StatusUnauthorized)
	}
	admin := loginVerified(t, f, tenantID, adminEmail)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/customers/SYNTH", admin, nil), http.StatusNotFound)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/appointments?from=x&to=y", admin, nil), http.StatusBadRequest)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/customers", admin, custhttp.CustomerJSON{LegalName: "SYNTH", DateOfBirth: "02/04/1990"}), http.StatusBadRequest)
	// The clinic routes are not mounted on a server without the services.
	plain := newFixture(t)
	tok := loginVerified(t, plain, tenantID, adminEmail)
	assertStatus(t, call(t, plain, http.MethodGet, "/v1/customers", tok, nil), http.StatusNotFound)
}
