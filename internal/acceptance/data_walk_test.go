package acceptance

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/customers/custhttp"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/server"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/testdb"
	"newmill-platform/internal/wire/clinicwire"
)

// TestDataWalkOverPostgres walks the clinic's daily work through the real
// server over the real PostgreSQL stores: a client created and edited, a
// clinician put on the care team (pending until the relay lands its record),
// a session note written and read back, an appointment booked, moved and
// cancelled, then the chain checked for every change.
func TestDataWalkOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	all, err := allmigrations.FS()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, all); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	sw, _ := json.Marshal(switches.Defaults())
	tenantID := newTestUUID(t)
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic) VALUES ($1, 'SYNTH Clinic Walk', true, $2, true)`,
		tenantID, string(sw)); err != nil {
		t.Fatalf("insert clinic: %v", err)
	}
	fieldKey := randomBytes(t, 32)
	pw := base64.RawURLEncoding.EncodeToString(randomBytes(t, 24))
	hash, err := password.Hash(pw)
	if err != nil {
		t.Fatal(err)
	}
	type person struct {
		id, email string
		secret    []byte
	}
	mk := func(role authz.Role, name string) person {
		p := person{id: newTestUUID(t), email: "synth-" + name + "-" + newTestUUID(t)[:8] + "@example.invalid"}
		p.secret, err = totp.NewSecret()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := fieldcrypt.Seal(fieldKey, p.secret, fieldcrypt.TOTPSecretAAD(tenantID, p.id))
		if err != nil {
			t.Fatal(err)
		}
		if err := pgusers.New(pool).Create(ctx, users.User{ID: p.id, TenantID: tenantID, Email: p.email,
			DisplayName: "SYNTH " + name, Role: role, PasswordHash: hash, TOTPSecretEnc: sealed, MFAEnabled: true, Synthetic: true}); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return p
	}
	admin, clin := mk(authz.RoleAdmin, "admin"), mk(authz.RoleClinician, "clinician")

	catalog, err := catalogpg.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	typeID := newTestUUID(t)
	if err := catalog.AddBookableType(ctx, scheduling.BookableType{ID: typeID, TenantID: tenantID, Name: "SYNTH Session", Length: 50 * time.Minute}); err != nil {
		t.Fatalf("add appointment type: %v", err)
	}

	data, relay, err := clinicwire.DataDeps(pool, fieldKey)
	if err != nil {
		t.Fatal(err)
	}
	clock := &testClock{at: time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)}
	srv := httptest.NewTLSServer(server.New(server.Deps{
		Users: pgusers.New(pool), Sessions: session.NewManager(pgsession.New(pool), clock.Now),
		Audit: audit.NewWriter(pgstore.New(pool)), FieldKey: fieldKey, Clock: clock.Now,
		Data: data.DataDeps, Relay: relay,
	}))
	t.Cleanup(srv.Close)
	f := &fixture{pool: pool, srv: srv, clock: clock, tenantID: tenantID}

	signIn := func(p person) string {
		f.email, f.password, f.secret = p.email, pw, p.secret
		tok := f.loginToken(t, pw)
		if status := f.mfaVerify(t, tok, f.otpCode(t)); status != http.StatusNoContent {
			t.Fatalf("mfa = %d", status)
		}
		clock.Add(31 * time.Second)
		return tok
	}
	adminTok, clinTok := signIn(admin), signIn(clin)
	must := func(want int, method, path, tok string, body any) []byte {
		t.Helper()
		status, out := f.call(t, method, path, tok, body)
		if status != want {
			t.Fatalf("%s %s = %d; want %d", method, path, status, want)
		}
		return out
	}
	idOf := func(b []byte) string {
		var v struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(b, &v)
		return v.ID
	}

	clientID := idOf(must(http.StatusCreated, http.MethodPost, "/v1/customers", adminTok,
		custhttp.CustomerJSON{LegalName: "SYNTH Walk Client", DateOfBirth: "1988-01-15", ReminderChannels: []string{"sms"}}))
	var c custhttp.CustomerJSON
	_ = json.Unmarshal(must(http.StatusOK, http.MethodGet, "/v1/customers/"+clientID, adminTok, nil), &c)
	c.Pronouns = "SYNTH they"
	must(http.StatusNoContent, http.MethodPost, "/v1/customers/"+clientID, adminTok, c)
	must(http.StatusNotFound, http.MethodGet, "/v1/customers/"+clientID, clinTok, nil)

	must(http.StatusCreated, http.MethodPost, "/v1/customers/"+clientID+"/care-team", adminTok, map[string]string{"clinician_id": clin.id})
	if out := must(http.StatusOK, http.MethodGet, "/v1/care-team/pending", adminTok, nil); strings.TrimSpace(string(out)) != "[]" {
		t.Fatalf("pending after the relay = %s", out)
	}
	must(http.StatusOK, http.MethodGet, "/v1/customers/"+clientID, clinTok, nil)

	noteID := idOf(must(http.StatusCreated, http.MethodPost, "/v1/customers/"+clientID+"/notes", clinTok,
		map[string]string{"kind": "session", "session_date": "2026-11-07", "body": "SYNTH walk note"}))
	must(http.StatusCreated, http.MethodPost, "/v1/customers/"+clientID+"/notes", clinTok,
		map[string]string{"kind": "addendum", "amends_note_id": noteID, "session_date": "2026-11-07", "body": "SYNTH walk addendum"})
	if out := must(http.StatusOK, http.MethodGet, "/v1/customers/"+clientID+"/notes", clinTok, nil); !strings.Contains(string(out), "SYNTH walk addendum") {
		t.Fatalf("notes = %s", out)
	}

	start := time.Date(2026, 11, 10, 16, 0, 0, 0, time.UTC)
	apptID := idOf(must(http.StatusCreated, http.MethodPost, "/v1/appointments", adminTok, map[string]any{
		"clinician_id": clin.id, "client_id": clientID, "type_id": typeID, "start": start, "end": start.Add(50 * time.Minute)}))
	if out := must(http.StatusOK, http.MethodGet, "/v1/appointments?from=2026-11-10T00:00:00Z&to=2026-11-11T00:00:00Z", clinTok, nil); !strings.Contains(string(out), apptID) {
		t.Fatalf("clinician day = %s", out)
	}
	must(http.StatusOK, http.MethodPost, "/v1/appointments/"+apptID+"/move", adminTok,
		map[string]any{"start": start.Add(time.Hour), "end": start.Add(110 * time.Minute)})
	must(http.StatusOK, http.MethodPost, "/v1/appointments/"+apptID+"/cancel", adminTok, nil)
	if out := must(http.StatusOK, http.MethodGet, "/v1/appointment-types", clinTok, nil); !strings.Contains(string(out), typeID) {
		t.Fatalf("types = %s", out)
	}

	// The window's own client speaks the same wire forms.
	cc, err := coreclient.New(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(31 * time.Second)
	if _, err := cc.Login(ctx, tenantID, clin.email, pw); err != nil {
		t.Fatalf("coreclient Login: %v", err)
	}
	f.secret = clin.secret
	if err := cc.VerifyMFA(ctx, f.otpCode(t)); err != nil {
		t.Fatalf("coreclient VerifyMFA: %v", err)
	}
	if list, err := cc.Clients(ctx); err != nil || len(list) != 1 || list[0].ID != clientID {
		t.Fatalf("coreclient Clients = %v, %v", list, err)
	}
	if rec, err := cc.GetClient(ctx, clientID); err != nil || rec.Pronouns != "SYNTH they" || rec.DateOfBirth != "1988-01-15" {
		t.Fatalf("coreclient GetClient = %v", err)
	}
	if ns, err := cc.Notes(ctx, clientID); err != nil || len(ns) != 2 || ns[1].AmendsNoteID != noteID {
		t.Fatalf("coreclient Notes = %d, %v", len(ns), err)
	}
	if team, err := cc.CareTeam(ctx, clientID); err != nil || len(team) != 1 || team[0].ClinicianID != clin.id || team[0].Pending {
		t.Fatalf("coreclient CareTeam = %v, %v", team, err)
	}
	if sched, err := cc.ScheduleRange(ctx, "", start.Add(-time.Hour), start.Add(5*time.Hour)); err != nil || len(sched.Appointments) != 1 || sched.Appointments[0].ClientID != clientID {
		t.Fatalf("coreclient ScheduleRange = %v, %v", sched, err)
	}
	if types, err := cc.AppointmentTypes(ctx); err != nil || len(types) != 1 || types[0].Minutes != 50 {
		t.Fatalf("coreclient AppointmentTypes = %v, %v", types, err)
	}

	events, err := pgstore.New(pool).All(ctx, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Action] = true
		if strings.Contains(e.ObjectID, "SYNTH") {
			t.Fatalf("record content in the chain: %s", e.Action)
		}
	}
	for _, want := range []string{"care_team.add", "client_note.write", "client_note.read",
		"scheduling.appointment.book", "scheduling.appointment.move", "scheduling.appointment.cancel"} {
		if !seen[want] {
			t.Errorf("no %s in the chain", want)
		}
	}
	var clientWrites int
	for a := range seen {
		if strings.HasPrefix(a, "customers.") && a != "customers.read" && a != "customers.list" {
			clientWrites++
		}
	}
	if clientWrites < 2 {
		t.Errorf("client create and update not both in the chain: %v", seen)
	}
}
