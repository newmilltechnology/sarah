package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	fakeClinic    = "6c6c6c6c-0000-4000-8000-000000000001"
	fakeAdmin     = "6c6c6c6c-0000-4000-8000-0000000000a1"
	fakeClinician = "6c6c6c6c-0000-4000-8000-0000000000c1"
	fakeClient    = "6c6c6c6c-0000-4000-8000-0000000000d1"
	fakeType      = "6c6c6c6c-0000-4000-8000-0000000000e1"
)

// fakeAPI answers like the server for one synthetic clinic.
type fakeAPI struct {
	role      string
	mfaOK     bool
	keyOK     bool
	failWith  error
	calls     []string
	notes     []coreclient.Note
	booked    []time.Time
	keyFinish json.RawMessage
}

func (f *fakeAPI) log(s string) { f.calls = append(f.calls, s) }

func (f *fakeAPI) Login(ctx context.Context, tenantID, email, password string) (bool, error) {
	f.log("login")
	if password != "SYNTH-right" {
		return false, &coreclient.APIError{Status: 401, Code: "unauthenticated"}
	}
	return true, nil
}
func (f *fakeAPI) VerifyMFA(ctx context.Context, code string) error {
	f.log("mfa")
	if code != "123456" {
		return &coreclient.APIError{Status: 401}
	}
	f.mfaOK = true
	return nil
}
func (f *fakeAPI) KeyMFABegin(ctx context.Context) (json.RawMessage, error) {
	f.log("keybegin")
	return json.RawMessage(`{"publicKey":{"challenge":"AAAA"}}`), nil
}
func (f *fakeAPI) KeyMFAFinish(ctx context.Context, a json.RawMessage) error {
	f.log("keyfinish")
	f.keyFinish = a
	if !f.keyOK {
		return &coreclient.APIError{Status: 401}
	}
	f.mfaOK = true
	return nil
}
func (f *fakeAPI) Me(ctx context.Context) (coreclient.Me, error) {
	if !f.mfaOK {
		return coreclient.Me{}, &coreclient.APIError{Status: 401}
	}
	id := fakeAdmin
	if f.role == "clinician" {
		id = fakeClinician
	}
	return coreclient.Me{UserID: id, TenantID: fakeClinic, Role: f.role, DisplayName: "SYNTH " + f.role}, nil
}
func (f *fakeAPI) Logout(ctx context.Context) error { f.log("logout"); return nil }
func (f *fakeAPI) Staff(ctx context.Context) ([]coreclient.Staff, error) {
	return []coreclient.Staff{{ID: fakeAdmin, DisplayName: "SYNTH Admin", Role: "admin"}, {ID: fakeClinician, DisplayName: "SYNTH Clinician", Role: "clinician"}}, nil
}
func (f *fakeAPI) Clients(ctx context.Context) ([]coreclient.ClientSummary, error) {
	if f.failWith != nil {
		return nil, f.failWith
	}
	return []coreclient.ClientSummary{{ID: fakeClient, DisplayName: "SYNTH <Alder>", Status: "active"}}, nil
}
func (f *fakeAPI) GetClient(ctx context.Context, id string) (coreclient.ClientRecord, error) {
	return coreclient.ClientRecord{ID: id, LegalName: "SYNTH Alder", Status: "active", Synthetic: true}, nil
}
func (f *fakeAPI) CreateClient(ctx context.Context, rec coreclient.ClientRecord) (string, error) {
	f.log("create:" + rec.LegalName)
	return fakeClient, nil
}
func (f *fakeAPI) UpdateClient(ctx context.Context, rec coreclient.ClientRecord) error {
	f.log("update:" + rec.City)
	return nil
}
func (f *fakeAPI) SetClientStatus(ctx context.Context, id, status string) error {
	f.log("status:" + status)
	return nil
}
func (f *fakeAPI) Notes(ctx context.Context, clientID string) ([]coreclient.Note, error) {
	return f.notes, nil
}
func (f *fakeAPI) WriteNote(ctx context.Context, clientID, kind, amends, day, body string) (string, error) {
	f.log("note:" + kind + ":" + amends)
	f.notes = append(f.notes, coreclient.Note{ID: "n" + kind, Kind: kind, AmendsNoteID: amends, SessionDate: day, Body: body, AuthorUserID: fakeClinician, CreatedAt: time.Now()})
	return "n", nil
}
func (f *fakeAPI) CareTeam(ctx context.Context, clientID string) ([]coreclient.Member, error) {
	return []coreclient.Member{{ID: "m1", ClinicianID: fakeClinician, ClientID: clientID, Pending: true}}, nil
}
func (f *fakeAPI) AddToCareTeam(ctx context.Context, clientID, clinicianID string) (string, error) {
	f.log("team:" + clinicianID)
	return "m2", nil
}
func (f *fakeAPI) EndCareTeam(ctx context.Context, memberID string) error {
	f.log("end:" + memberID)
	return nil
}
func (f *fakeAPI) PendingCareTeam(ctx context.Context) ([]coreclient.Member, error) {
	return []coreclient.Member{{ID: "m1"}}, nil
}
func (f *fakeAPI) ScheduleRange(ctx context.Context, clinicianID string, from, to time.Time) (coreclient.Schedule, error) {
	f.log("range:" + clinicianID)
	start := time.Date(2026, 11, 23, 15, 0, 0, 0, time.UTC)
	return coreclient.Schedule{Appointments: []coreclient.Appointment{{ID: "a1", ClinicianID: fakeClinician, ClientID: fakeClient,
		TypeID: fakeType, Start: start, End: start.Add(50 * time.Minute), Status: "booked"}}}, nil
}
func (f *fakeAPI) Book(ctx context.Context, clinicianID, clientID, typeID string, start, end time.Time) (coreclient.Appointment, error) {
	f.booked = append(f.booked, start, end)
	return coreclient.Appointment{}, nil
}
func (f *fakeAPI) Move(ctx context.Context, id string, start, end time.Time) (coreclient.Appointment, error) {
	f.log("move:" + id)
	return coreclient.Appointment{}, nil
}
func (f *fakeAPI) Cancel(ctx context.Context, id string) (coreclient.Appointment, error) {
	f.log("cancel:" + id)
	return coreclient.Appointment{}, &coreclient.APIError{Status: 409}
}
func (f *fakeAPI) MarkAttendance(ctx context.Context, id string, attended bool) (coreclient.Appointment, error) {
	return coreclient.Appointment{}, nil
}
func (f *fakeAPI) AppointmentTypes(ctx context.Context) ([]coreclient.AppointmentType, error) {
	return []coreclient.AppointmentType{{ID: fakeType, Name: "SYNTH Session", Minutes: 50}}, nil
}
func (f *fakeAPI) KeyRegisterBegin(ctx context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"publicKey":{"challenge":"AAAA"}}`), nil
}
func (f *fakeAPI) KeyRegisterFinish(ctx context.Context, name string, c json.RawMessage) (string, error) {
	f.log("addkey:" + name)
	return "k1", nil
}
func (f *fakeAPI) Keys(ctx context.Context) ([]coreclient.KeyInfo, error) {
	return []coreclient.KeyInfo{{ID: "k1", Name: "SYNTH blue key", CreatedAt: time.Now()}}, nil
}
func (f *fakeAPI) RemoveKey(ctx context.Context, id string) error { f.log("rmkey:" + id); return nil }

func send(h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sendJSON(h http.Handler, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func signedIn(t *testing.T, role string) (*liveHandler, *fakeAPI) {
	t.Helper()
	f := &fakeAPI{role: role}
	h := newLiveHandler(f, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	if rec := send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}}); rec.Header().Get("Location") != "/signin/second" {
		t.Fatalf("password step went to %q", rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("code step went to %q: %s", rec.Header().Get("Location"), rec.Body.String())
	}
	return h, f
}

func TestSignInWithCode(t *testing.T) {
	f := &fakeAPI{role: "admin"}
	h := newLiveHandler(f, time.UTC)
	if rec := send(h, http.MethodGet, "/", nil); rec.Header().Get("Location") != "/signin" {
		t.Fatal("a signed-out window showed a page")
	}
	rec := send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-wrong"}})
	if !strings.Contains(rec.Body.String(), "Sign-in failed") || strings.Contains(rec.Body.String(), "SYNTH-wrong") {
		t.Fatal("a wrong password did not fail cleanly")
	}
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	rec = send(h, http.MethodGet, "/signin/second", nil)
	if !strings.Contains(rec.Body.String(), "Use security key") || !strings.Contains(rec.Body.String(), "6-digit code") {
		t.Fatal("the second step does not offer both the key and the code")
	}
	rec = send(h, http.MethodPost, "/signin/code", url.Values{"code": {"000000"}})
	if !strings.Contains(rec.Body.String(), "did not work") {
		t.Fatal("a wrong code was not refused")
	}
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatal("the right code did not sign in")
	}
	rec = send(h, http.MethodGet, "/", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "SYNTH &lt;Alder&gt;") || !strings.Contains(rec.Body.String(), "waiting for the audit log") {
		t.Fatalf("clients page = %d %s", rec.Code, rec.Body.String())
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
		t.Fatalf("CSP = %q", csp)
	}
	send(h, http.MethodPost, "/signout", url.Values{})
	if rec := send(h, http.MethodGet, "/", nil); rec.Header().Get("Location") != "/signin" {
		t.Fatal("sign out did not sign out")
	}
}

func TestSignInWithKey(t *testing.T) {
	f := &fakeAPI{role: "clinician"}
	h := newLiveHandler(f, time.UTC)
	if rec := sendJSON(h, "/signin/key/begin", "{}"); rec.Header().Get("Location") != "/signin" {
		t.Fatal("key begin before the password step was not refused")
	}
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	rec := sendJSON(h, "/signin/key/begin", "{}")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "challenge") {
		t.Fatalf("key begin = %d %s", rec.Code, rec.Body.String())
	}
	if rec := sendJSON(h, "/signin/key/finish", `{"id":"x"}`); rec.Code != 401 {
		t.Fatalf("a refused key = %d", rec.Code)
	}
	if rec := sendJSON(h, "/signin/key/finish", `not json`); rec.Code != 400 {
		t.Fatalf("a broken answer = %d", rec.Code)
	}
	f.keyOK = true
	rec = sendJSON(h, "/signin/key/finish", `{"id":"x","response":{}}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"next":"/"`) || string(f.keyFinish) != `{"id":"x","response":{}}` {
		t.Fatalf("key finish = %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, http.MethodGet, "/", nil); rec.Code != 200 {
		t.Fatal("the key did not sign in")
	}
}

func TestChartNotesAndCareTeam(t *testing.T) {
	h, f := signedIn(t, "clinician")
	f.notes = []coreclient.Note{{ID: "n0", Kind: "session", SessionDate: "2026-11-20", Body: "SYNTH <b>note</b>", AuthorUserID: fakeClinician}}
	rec := send(h, http.MethodGet, "/clients/"+fakeClient, nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "SYNTH &lt;b&gt;note&lt;/b&gt;") || !strings.Contains(body, "Save note") || !strings.Contains(body, "Add an addendum") {
		t.Fatalf("chart = %d %s", rec.Code, body)
	}
	if strings.Contains(body, "Add to care team") {
		t.Fatal("a clinician was offered the care-team controls")
	}
	rec = send(h, http.MethodPost, "/clients/"+fakeClient+"/notes", url.Values{"session_date": {"2026-11-23"}, "body": {"SYNTH new note"}})
	if !strings.HasPrefix(rec.Header().Get("Location"), "/clients/"+fakeClient) {
		t.Fatalf("note save went to %q", rec.Header().Get("Location"))
	}
	send(h, http.MethodPost, "/clients/"+fakeClient+"/notes", url.Values{"amends": {"n0"}, "session_date": {"2026-11-20"}, "body": {"SYNTH fix"}})
	if rec := send(h, http.MethodPost, "/clients/"+fakeClient+"/notes", url.Values{"body": {"  "}}); !strings.Contains(rec.Body.String(), "Write the note first") {
		t.Fatal("an empty note was sent")
	}
	want := []string{"note:session:", "note:addendum:n0"}
	got := strings.Join(f.calls, ",")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("calls %s lack %s", got, w)
		}
	}

	ha, fa := signedIn(t, "admin")
	body = send(ha, http.MethodGet, "/clients/"+fakeClient, nil).Body.String()
	if !strings.Contains(body, "Add to care team") || strings.Contains(body, "Save note") {
		t.Fatal("the admin's chart controls are wrong")
	}
	send(ha, http.MethodPost, "/clients/"+fakeClient+"/care-team", url.Values{"clinician_id": {fakeClinician}})
	send(ha, http.MethodPost, "/clients/"+fakeClient+"/care-team/end", url.Values{"member_id": {"m1"}})
	send(ha, http.MethodPost, "/clients/"+fakeClient+"/edit", url.Values{"legal_name": {"SYNTH Alder"}, "city": {"SYNTH City"}})
	send(ha, http.MethodPost, "/clients/"+fakeClient+"/status", url.Values{"status": {"discharged"}})
	send(ha, http.MethodPost, "/clients/new", url.Values{"legal_name": {"SYNTH New"}})
	got = strings.Join(fa.calls, ",")
	for _, w := range []string{"team:" + fakeClinician, "end:m1", "update:SYNTH City", "status:discharged", "create:SYNTH New"} {
		if !strings.Contains(got, w) {
			t.Errorf("calls %s lack %s", got, w)
		}
	}
}

func TestSchedule(t *testing.T) {
	h, f := signedIn(t, "clinician")
	rec := send(h, http.MethodGet, "/schedule?day=2026-11-23", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "15:00 to 15:50") || !strings.Contains(rec.Body.String(), "SYNTH Session") {
		t.Fatalf("schedule = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(strings.Join(f.calls, ","), "range:"+fakeClinician) {
		t.Fatal("a clinician's schedule did not default to their own")
	}
	send(h, http.MethodPost, "/appointments/book", url.Values{"day": {"2026-11-23"}, "client_id": {fakeClient}, "clinician_id": {fakeClinician},
		"type_id": {fakeType}, "date": {"2026-11-24"}, "time": {"10:30"}})
	if len(f.booked) != 2 || !f.booked[0].Equal(time.Date(2026, 11, 24, 10, 30, 0, 0, time.UTC)) || f.booked[1].Sub(f.booked[0]) != 50*time.Minute {
		t.Fatalf("booked = %v", f.booked)
	}
	rec = send(h, http.MethodPost, "/appointments/a1/cancel", url.Values{"day": {"2026-11-23"}})
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "error=") {
		t.Fatalf("a refused cancel went to %q", loc)
	}
	rec = send(h, http.MethodPost, "/appointments/a1/move", url.Values{"day": {"2026-11-23"}, "date": {"2026-11-25"}, "time": {"09:00"}, "minutes": {"50"}})
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "notice=Moved") {
		t.Fatalf("move went to %q", loc)
	}
}

func TestKeysPageAndSessionLoss(t *testing.T) {
	h, f := signedIn(t, "admin")
	if body := send(h, http.MethodGet, "/keys", nil).Body.String(); !strings.Contains(body, "SYNTH blue key") || !strings.Contains(body, "never") {
		t.Fatalf("keys page = %s", body)
	}
	if rec := sendJSON(h, "/keys/finish", `{"name":"SYNTH red","credential":{"id":"x"}}`); rec.Code != 200 {
		t.Fatalf("add key = %d", rec.Code)
	}
	send(h, http.MethodPost, "/keys/remove", url.Values{"id": {"k1"}})
	if got := strings.Join(f.calls, ","); !strings.Contains(got, "addkey:SYNTH red") || !strings.Contains(got, "rmkey:k1") {
		t.Fatalf("calls = %s", got)
	}
	// A cross-site post is refused before anything runs.
	r := httptest.NewRequest(http.MethodPost, "/keys/remove", strings.NewReader("id=k1"))
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-site post = %d", w.Code)
	}
	// The server ending the session sends the window back to sign-in.
	f.failWith = &coreclient.APIError{Status: 401}
	if rec := send(h, http.MethodGet, "/", nil); !strings.Contains(rec.Body.String(), "Sign in again") {
		t.Fatal("a lost session did not go back to sign-in")
	}
	if rec := send(h, http.MethodGet, "/schedule", nil); rec.Header().Get("Location") != "/signin" {
		t.Fatal("the window stayed signed in after the session ended")
	}
}

func (f *fakeAPI) Backup(ctx context.Context) (coreclient.BackupStatus, error) {
	return coreclient.BackupStatus{Dir: `C:\ProgramData\Bedstone\backups`, IsDefault: true, Copies: []string{"2026-11-20 08:00 (UTC)"}}, nil
}
func (f *fakeAPI) BackupNow(ctx context.Context) (coreclient.BackupStatus, error) {
	f.log("backupnow")
	return f.Backup(ctx)
}
func (f *fakeAPI) SetBackupFolder(ctx context.Context, dir string) (coreclient.BackupStatus, error) {
	f.log("folder:" + dir)
	return coreclient.BackupStatus{Dir: dir}, nil
}

func TestBackupPage(t *testing.T) {
	h, f := signedIn(t, "admin")
	body := send(h, http.MethodGet, "/backup", nil).Body.String()
	if !strings.Contains(body, "this computer's own disk") || !strings.Contains(body, "1 of 14") {
		t.Fatalf("backup page = %s", body)
	}
	send(h, http.MethodPost, "/backup", url.Values{"action": {"now"}})
	body = send(h, http.MethodPost, "/backup", url.Values{"action": {"folder"}, "dir": {`E:\SYNTH`}}).Body.String()
	if strings.Contains(body, "own disk") || !strings.Contains(strings.Join(f.calls, ","), `folder:E:\SYNTH`) || !strings.Contains(strings.Join(f.calls, ","), "backupnow") {
		t.Fatalf("calls = %v", f.calls)
	}
	hc, _ := signedIn(t, "clinician")
	if rec := send(hc, http.MethodGet, "/backup", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("a clinician reached the backup page: %d", rec.Code)
	}
	if strings.Contains(send(hc, http.MethodGet, "/", nil).Body.String(), `href="/backup"`) {
		t.Fatal("a clinician was shown the Backup link")
	}
}

func TestFiveFailedSecondStepsStartOver(t *testing.T) {
	f := &fakeAPI{role: "admin"}
	h := newLiveHandler(f, time.UTC)
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	for i := 0; i < 2; i++ {
		if rec := sendJSON(h, "/signin/key/finish", `{"id":"x"}`); rec.Code != 401 {
			t.Fatalf("key try %d = %d", i, rec.Code)
		}
	}
	for i := 0; i < 2; i++ {
		if body := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"000000"}}).Body.String(); !strings.Contains(body, "did not work") {
			t.Fatalf("code try %d: %s", i, body)
		}
	}
	body := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"000000"}}).Body.String()
	if !strings.Contains(body, "Too many tries") || !strings.Contains(body, `action="/signin"`) {
		t.Fatalf("fifth failure did not start over: %s", body)
	}
	if rec := send(h, http.MethodGet, "/signin/second", nil); rec.Header().Get("Location") != "/signin" {
		t.Fatal("the window stayed on the second step after the sign-in ended")
	}
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatal("a fresh sign-in did not start the count again")
	}
}

// A window left alone locks itself: the page's watcher learns it from
// /session/state with no click, and every later request goes to sign-in.
func TestIdleWindowLocksWithoutAClick(t *testing.T) {
	h, f := signedIn(t, "clinician")
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	send(h, http.MethodGet, "/", nil) // activity at 12:00
	if body := send(h, http.MethodGet, "/", nil).Body.String(); !strings.Contains(body, `src="/ui/session.js"`) {
		t.Fatal("a signed-in page does not load the watcher")
	}
	now = now.Add(lockIdle - time.Minute)
	if body := send(h, http.MethodGet, "/session/state", nil).Body.String(); !strings.Contains(body, `"locked":false`) {
		t.Fatalf("locked too early: %s", body)
	}
	// A poll is not activity: the clock keeps running.
	now = now.Add(time.Minute)
	if body := send(h, http.MethodGet, "/session/state", nil).Body.String(); !strings.Contains(body, `"locked":true`) {
		t.Fatalf("did not lock after %v idle: %s", lockIdle, body)
	}
	if !strings.Contains(strings.Join(f.calls, ","), "logout") {
		t.Fatal("the lock did not sign out of the server")
	}
	if rec := send(h, http.MethodGet, "/clients/"+fakeClient, nil); rec.Header().Get("Location") != "/signin" {
		t.Fatal("a locked window still served a client page")
	}
	if body := send(h, http.MethodGet, "/signin?locked=1", nil).Body.String(); !strings.Contains(body, "Signed out to protect client information") {
		t.Fatal("the sign-in page does not say why")
	}
	if strings.Contains(send(h, http.MethodGet, "/signin", nil).Body.String(), "session.js") {
		t.Fatal("the sign-in page loads the watcher")
	}
}

func TestActivityKeepsTheWindowOpen(t *testing.T) {
	h, _ := signedIn(t, "clinician")
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	send(h, http.MethodGet, "/", nil)
	for i := 0; i < 5; i++ {
		now = now.Add(10 * time.Minute)
		if body := sendJSON(h, "/session/state", "").Body.String(); !strings.Contains(body, `"locked":false`) {
			t.Fatalf("activity at step %d did not keep it open: %s", i, body)
		}
	}
}

func TestRequestAfterIdleLocksEvenWithoutTheWatcher(t *testing.T) {
	h, _ := signedIn(t, "admin")
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	send(h, http.MethodGet, "/", nil)
	now = now.Add(lockIdle)
	if rec := send(h, http.MethodGet, "/", nil); rec.Header().Get("Location") != "/signin?locked=1" {
		t.Fatalf("an idle request went to %q", rec.Header().Get("Location"))
	}
}

func TestSignInLifetimeLocks(t *testing.T) {
	h, _ := signedIn(t, "admin")
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	h.mu.Lock()
	h.signedInAt, h.lastActive = now, now
	h.mu.Unlock()
	for elapsed := time.Duration(0); elapsed < lockLife; elapsed += 10 * time.Minute {
		now = now.Add(10 * time.Minute)
		sendJSON(h, "/session/state", "")
	}
	if body := send(h, http.MethodGet, "/session/state", nil).Body.String(); !strings.Contains(body, `"locked":true`) {
		t.Fatalf("did not lock at the sign-in's limit: %s", body)
	}
}

// After a completed sign-in the sign-in page offers its clinic and email
// (never the password) for the sign-in's 10-hour window, through locks
// and sign-outs; a password step alone remembers nothing.
func TestSignInPageRemembersClinicAndEmail(t *testing.T) {
	f := &fakeAPI{role: "admin"}
	h := newLiveHandler(f, time.UTC)
	now := time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC)
	h.clock = func() time.Time { return now }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth.remember@example.test"}, "password": {"SYNTH-right"}})
	send(h, http.MethodPost, "/signout", url.Values{})
	if body := send(h, http.MethodGet, "/signin", nil).Body.String(); strings.Contains(body, "synth.remember@example.test") {
		t.Fatal("an unfinished sign-in was remembered")
	}
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth.remember@example.test"}, "password": {"SYNTH-right"}})
	send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}})
	send(h, http.MethodPost, "/signout", url.Values{})
	body := send(h, http.MethodGet, "/signin", nil).Body.String()
	if !strings.Contains(body, `value="synth.remember@example.test"`) || !strings.Contains(body, `value="`+fakeClinic+`"`) || strings.Contains(body, "SYNTH-right") {
		t.Fatalf("sign-in page after sign-out: %s", body)
	}
	now = now.Add(lockLife)
	if body := send(h, http.MethodGet, "/signin", nil).Body.String(); strings.Contains(body, "synth.remember@example.test") {
		t.Fatal("the email was offered after the window ended")
	}
	if lockLife != 10*time.Hour-5*time.Minute {
		t.Fatalf("lockLife = %v", lockLife)
	}
}

func (f *fakeAPI) StartEnrollment(ctx context.Context, tenantID, email, setupCode string) (coreclient.EnrollStart, error) {
	f.log("enrollstart:" + email)
	if setupCode != "GOOD-CODE-0000" {
		return coreclient.EnrollStart{}, &coreclient.APIError{Status: 401}
	}
	return coreclient.EnrollStart{Ticket: "SYNTHTICKET", Secret: "ABCDEFGHIJKLMNOP", OTPAuthURI: "otpauth://totp/Bedstone:x?secret=ABCDEFGHIJKLMNOP"}, nil
}
func (f *fakeAPI) FinishEnrollment(ctx context.Context, ticket, code, password string) error {
	f.log("enrollfinish:" + ticket + ":" + code)
	if code != "123456" {
		return &coreclient.APIError{Status: 401}
	}
	return nil
}
func (f *fakeAPI) StaffList(ctx context.Context) ([]coreclient.StaffMember, error) {
	return []coreclient.StaffMember{{ID: fakeAdmin, DisplayName: "SYNTH Admin", Email: "a@x.test", Role: "admin", Status: "active"},
		{ID: fakeClinician, DisplayName: "SYNTH Clinician", Email: "c@x.test", Role: "clinician", Status: "active", Keys: 1}}, nil
}
func (f *fakeAPI) AddStaff(ctx context.Context, name, email, role string) (coreclient.SetupCode, error) {
	f.log("addstaff:" + name + ":" + role)
	return coreclient.SetupCode{ID: "n1", SetupCode: "ABCD-EFGH-JKMN", ExpiresAt: time.Now().Add(72 * time.Hour)}, nil
}
func (f *fakeAPI) StaffAction(ctx context.Context, id, action string) (*coreclient.SetupCode, error) {
	f.log("staff:" + id + ":" + action)
	if action == "reset" || action == "invite" {
		return &coreclient.SetupCode{SetupCode: "WXYZ-WXYZ-WXYZ", ExpiresAt: time.Now()}, nil
	}
	return nil, nil
}
func (f *fakeAPI) SetSwitch(ctx context.Context, name, level string) error {
	f.log("switch:" + name + ":" + level)
	if name == "min_necessary" {
		return &coreclient.APIError{Status: 403}
	}
	return nil
}
func (f *fakeAPI) SwitchSettings(ctx context.Context) (coreclient.SwitchState, error) {
	return coreclient.SwitchState{Switches: map[string]string{"mfa": "full", "audit_reads": "lower", "min_necessary": "full"}, Locked: []string{"min_necessary"}}, nil
}

func TestSettingsPage(t *testing.T) {
	h, f := signedIn(t, "admin")
	h.prefs = filepath.Join(t.TempDir(), "prefs.json")
	body := send(h, http.MethodGet, "/settings", nil).Body.String()
	for _, want := range []string{"Second sign-in step (2FA)", "Follow Windows", `href="/keys"`, `href="/backup"`, "locked", "Turn off"} {
		if !strings.Contains(body, want) {
			t.Errorf("settings lacks %q", want)
		}
	}
	send(h, http.MethodPost, "/settings/switch", url.Values{"name": {"mfa"}, "on": {"no"}})
	rec := send(h, http.MethodPost, "/settings/switch", url.Values{"name": {"min_necessary"}, "on": {"no"}})
	if !strings.Contains(rec.Body.String(), "locked for this clinic") {
		t.Fatal("a refused switch did not say why")
	}
	if !strings.Contains(strings.Join(f.calls, ","), "switch:mfa:lower") {
		t.Fatalf("calls = %v", f.calls)
	}
	send(h, http.MethodPost, "/settings/theme", url.Values{"theme": {"light"}})
	if loadTheme(h.prefs) != "light" {
		t.Fatal("the theme was not saved")
	}
	css := send(h, http.MethodGet, "/ui/workshop.css", nil).Body.String()
	if strings.Contains(css, "prefers-color-scheme: light") || !strings.Contains(css, "@media all") {
		t.Fatal("the light theme was not applied to the stylesheet")
	}
	hc, _ := signedIn(t, "clinician")
	if body := send(hc, http.MethodGet, "/settings", nil).Body.String(); strings.Contains(body, "Clinic security") {
		t.Fatal("a clinician sees the clinic switches")
	}
}

func TestStaffPageAndEnrollment(t *testing.T) {
	h, f := signedIn(t, "admin")
	body := send(h, http.MethodGet, "/staff", nil).Body.String()
	if !strings.Contains(body, "SYNTH Clinician") || !strings.Contains(body, "Reset phone or key") {
		t.Fatalf("staff page = %s", body)
	}
	body = send(h, http.MethodPost, "/staff/add", url.Values{"display_name": {"SYNTH Newbie"}, "email": {"n@x.test"}, "role": {"front_desk"}}).Body.String()
	if !strings.Contains(body, "ABCD-EFGH-JKMN") || !strings.Contains(body, "never shown again") {
		t.Fatal("the setup code was not shown once")
	}
	body = send(h, http.MethodPost, "/staff/"+fakeClinician+"/reset", url.Values{"name": {"SYNTH Clinician"}}).Body.String()
	if !strings.Contains(body, "WXYZ-WXYZ-WXYZ") {
		t.Fatal("reset did not show the new code")
	}
	hc, _ := signedIn(t, "clinician")
	if rec := send(hc, http.MethodGet, "/staff", nil); rec.Code != http.StatusNotFound {
		t.Fatal("a clinician reached the staff page")
	}
	_ = f

	// Enrollment, signed out.
	ho := newLiveHandler(&fakeAPI{role: "clinician"}, time.UTC)
	if body := send(ho, http.MethodGet, "/signin", nil).Body.String(); !strings.Contains(body, `href="/enroll"`) {
		t.Fatal("sign-in does not offer setup")
	}
	if body := send(ho, http.MethodPost, "/enroll", url.Values{"clinic": {fakeClinic}, "email": {"n@x.test"}, "setup_code": {"BAD"}}).Body.String(); !strings.Contains(body, "did not work") {
		t.Fatal("a bad setup code was accepted")
	}
	body = send(ho, http.MethodPost, "/enroll", url.Values{"clinic": {fakeClinic}, "email": {"n@x.test"}, "setup_code": {"GOOD-CODE-0000"}}).Body.String()
	if !strings.Contains(body, "ABCD EFGH IJKL MNOP") || !strings.Contains(body, `name="ticket" value="SYNTHTICKET"`) {
		t.Fatalf("step two = %s", body)
	}
	if body := send(ho, http.MethodPost, "/enroll", url.Values{"ticket": {"SYNTHTICKET"}, "secret": {"ABCDEFGHIJKLMNOP"}, "code": {"123456"}, "password": {"SYNTH-long-enough"}, "password2": {"SYNTH-different!!"}}).Body.String(); !strings.Contains(body, "not the same") {
		t.Fatal("mismatched passwords were sent")
	}
	if body := send(ho, http.MethodPost, "/enroll", url.Values{"ticket": {"SYNTHTICKET"}, "secret": {"ABCDEFGHIJKLMNOP"}, "code": {"123456"}, "password": {"SYNTH-long-enough"}, "password2": {"SYNTH-long-enough"}}).Body.String(); !strings.Contains(body, "set up. Sign in") {
		t.Fatalf("finish = %s", body)
	}
}

func (f *fakeAPI) ModuleSettings(ctx context.Context) ([]coreclient.ModuleSetting, error) {
	return []coreclient.ModuleSetting{
		{Key: "notes.cosign_required", Module: "notes", Label: "SYNTH co-sign", Kind: "bool", Value: "false"},
		{Key: "notes.style", Module: "notes", Label: "SYNTH style", Kind: "choice", Value: "soap", Choices: []string{"soap", "dap"}},
		{Key: "claims.payer", Module: "claims", Label: "SYNTH payer", Kind: "text", Value: "x", Locked: true},
	}, nil
}
func (f *fakeAPI) SetModuleSetting(ctx context.Context, key, value string) error {
	f.log("module:" + key + "=" + value)
	return nil
}

func TestModuleSettingsSection(t *testing.T) {
	h, f := signedIn(t, "admin")
	body := send(h, http.MethodGet, "/settings", nil).Body.String()
	for _, want := range []string{"<h2>notes</h2>", "<h2>claims</h2>", "SYNTH co-sign", `<option value="dap">dap</option>`, "locked</span> x"} {
		if !strings.Contains(body, want) {
			t.Errorf("settings lacks %q", want)
		}
	}
	send(h, http.MethodPost, "/settings/module", url.Values{"key": {"notes.cosign_required"}, "kind": {"bool"}, "value": {"true"}})
	if !strings.Contains(strings.Join(f.calls, ","), "module:notes.cosign_required=true") {
		t.Fatalf("calls = %v", f.calls)
	}
}
