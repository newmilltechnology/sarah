package visitweb

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/telehealth"
)

const outsider = "44444444-4444-4444-8444-444444444444"

func (r *rig) staff(t *testing.T) *Staff {
	t.Helper()
	s, err := NewStaff(r.svc, r.store, r.hub, "https://portal.example.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.poll = 10 * time.Millisecond
	return s
}

func staffDo(s *Staff, a authz.Actor, method, path, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	for _, rt := range s.Routes() {
		h := rt.Handler
		mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, r *http.Request) { h(w, r, a) })
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestNewStaffRefusesNil(t *testing.T) {
	if _, err := NewStaff(nil, nil, nil, "", nil); err == nil {
		t.Fatal("nil dependencies accepted")
	}
}

func TestStaffRoutesArePrefixed(t *testing.T) {
	r := newRig(t)
	for _, rt := range r.staff(t).Routes() {
		_, path, _ := strings.Cut(rt.Pattern, " ")
		if !strings.HasPrefix(path, "/v1/telehealth/") || rt.Handler == nil {
			t.Fatalf("route %q", rt.Pattern)
		}
	}
}

func TestStaffOpenGivesAWorkingClientLink(t *testing.T) {
	r := newRig(t)
	s := r.staff(t)
	a := clinicianActor()
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits", `{"appointmentId":"`+apptID+`"}`); rec.Code != http.StatusConflict {
		t.Fatalf("second open: %d", rec.Code)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+r.opened.Visit.ID+"/end", ""); rec.Code != http.StatusOK {
		t.Fatalf("end: %d", rec.Code)
	}
	rec := staffDo(s, a, "POST", "/v1/telehealth/visits", `{"appointmentId":"`+apptID+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("open: %d %s", rec.Code, rec.Body.String())
	}
	var out visitJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Status != "scheduled" || out.ICEServers == nil {
		t.Fatalf("body: %v", err)
	}
	want := "https://portal.example.invalid" + Prefix + tenantA + "."
	if !strings.HasPrefix(out.ClientLink, want) {
		t.Fatal("client link has the wrong shape")
	}
	secret := strings.TrimPrefix(out.ClientLink, want)
	if j, err := r.svc.Join(context.Background(), tenantA, secret); err != nil || j.Role != telehealth.ClientRole {
		t.Fatalf("link did not join: %v", err)
	}
	if strings.Contains(staffDo(s, a, "GET", "/v1/telehealth/visits/"+out.ID, "").Body.String(), secret) {
		t.Fatal("a later read shows the link")
	}
	for name, c := range map[string]struct {
		a    authz.Actor
		body string
		want int
	}{
		"bad body":     {a, `nope`, http.StatusBadRequest},
		"bad id":       {a, `{"appointmentId":"x"}`, http.StatusBadRequest},
		"off team":     {authz.Actor{TenantID: tenantA, UserID: outsider, Role: authz.RoleClinician, MFAVerified: true}, `{"appointmentId":"` + apptID + `"}`, http.StatusNotFound},
		"other clinic": {authz.Actor{TenantID: "22222222-2222-4222-8222-222222222222", UserID: clinician, Role: authz.RoleClinician, MFAVerified: true}, `{"appointmentId":"` + apptID + `"}`, http.StatusNotFound},
	} {
		if rec := staffDo(s, c.a, "POST", "/v1/telehealth/visits", c.body); rec.Code != c.want {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

func TestStaffAdmitEndAndSignal(t *testing.T) {
	r := newRig(t)
	s := r.staff(t)
	a := clinicianActor()
	id := r.opened.Visit.ID
	off := authz.Actor{TenantID: tenantA, UserID: outsider, Role: authz.RoleClinician, MFAVerified: true}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/admit", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("admit before the client waits: %d", rec.Code)
	}
	r.join(t)
	if rec := staffDo(s, off, "POST", "/v1/telehealth/visits/"+id+"/admit", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("admit by an outsider: %d", rec.Code)
	}
	offer := `{"type":"offer","data":{"sdp":"synthetic"}}`
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/signal", offer); rec.Code != http.StatusConflict {
		t.Fatalf("signal before admit: %d", rec.Code)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/admit", ""); rec.Code != http.StatusOK {
		t.Fatalf("admit: %d", rec.Code)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/signal", offer); rec.Code != http.StatusConflict {
		t.Fatalf("client not connected: %d", rec.Code)
	}
	msgs, leave := r.hub.Subscribe(tenantA, id, telehealth.ClientRole)
	defer leave()
	if rec := staffDo(s, off, "POST", "/v1/telehealth/visits/"+id+"/signal", offer); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider signal: %d", rec.Code)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/signal", `{"type":"answer"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("answer from clinician: %d", rec.Code)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/signal", offer); rec.Code != http.StatusNoContent {
		t.Fatalf("signal: %d", rec.Code)
	}
	if m := <-msgs; m.Type != TypeOffer {
		t.Fatalf("client got %+v", m)
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/end", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ended"`) {
		t.Fatalf("end: %d", rec.Code)
	}
	if m := <-msgs; m.Type != TypeBye {
		t.Fatalf("client got %+v, want bye", m)
	}
}

func TestStaffEvents(t *testing.T) {
	r := newRig(t)
	s := r.staff(t)
	a := clinicianActor()
	mux := http.NewServeMux()
	for _, rt := range s.Routes() {
		h := rt.Handler
		mux.HandleFunc(rt.Pattern, func(w http.ResponseWriter, q *http.Request) { h(w, q, a) })
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/telehealth/visits/" + r.opened.Visit.ID + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	ch := make(chan sse, 16)
	go readEvents(t, bufio.NewScanner(resp.Body), ch)
	if e := next(t, ch); e.event != "status" || !strings.Contains(e.data, "scheduled") {
		t.Fatalf("first event %+v", e)
	}
	r.join(t)
	if e := next(t, ch); e.event != "status" || !strings.Contains(e.data, "waiting") {
		t.Fatalf("waiting event %+v", e)
	}
	if rec := staffDo(s, clinicianActor(), "GET", "/v1/telehealth/visits/"+outsider+"/events", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing visit: %d", rec.Code)
	}
}

func TestStaffFindsTheOpenVisitByAppointment(t *testing.T) {
	r := newRig(t)
	s := r.staff(t)
	a := clinicianActor()
	id := r.opened.Visit.ID
	rec := staffDo(s, a, "GET", "/v1/telehealth/visits?appointment_id="+apptID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+id+`"`) {
		t.Fatalf("find: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "clientLink") {
		t.Fatal("find returned the client's link again")
	}
	off := authz.Actor{TenantID: tenantA, UserID: outsider, Role: authz.RoleClinician, MFAVerified: true}
	for _, c := range []struct {
		who  authz.Actor
		appt string
		want int
	}{
		{off, apptID, http.StatusNotFound},
		{a, "7777aaaa-7777-4777-8777-000000000000", http.StatusNotFound},
		{a, "not-a-uuid", http.StatusBadRequest},
		{a, "", http.StatusBadRequest},
	} {
		if rec := staffDo(s, c.who, "GET", "/v1/telehealth/visits?appointment_id="+c.appt, ""); rec.Code != c.want {
			t.Fatalf("find %q as %s: %d, want %d", c.appt, c.who.UserID, rec.Code, c.want)
		}
	}
	if rec := staffDo(s, a, "POST", "/v1/telehealth/visits/"+id+"/end", ""); rec.Code != http.StatusOK {
		t.Fatalf("end: %d", rec.Code)
	}
	if rec := staffDo(s, a, "GET", "/v1/telehealth/visits?appointment_id="+apptID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("find after the end: %d", rec.Code)
	}
}
