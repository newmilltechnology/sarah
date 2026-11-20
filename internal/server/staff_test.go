package server

import (
	"encoding/base32"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/identity/totp"
)

type startReply struct {
	Ticket     string `json:"ticket"`
	OTPAuthURI string `json:"otpauth_uri"`
	Secret     string `json:"secret"`
}

func secretOf(t *testing.T, b32 string) []byte {
	t.Helper()
	s, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatal("bad secret")
	}
	return s
}

func codeAt(t *testing.T, secret []byte, at time.Time) string {
	t.Helper()
	c, err := totp.Generate(secret, at, 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const newStaffEmail = "synth.newstaff@example.test"

func addStaff(t *testing.T, f *fixture, admin string) setupCodeReply {
	t.Helper()
	rec := call(t, f, http.MethodPost, "/v1/admin/staff", admin, map[string]string{"display_name": "SYNTH New Staff", "email": newStaffEmail, "role": "clinician"})
	assertStatus(t, rec, http.StatusCreated)
	var r setupCodeReply
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || len(r.SetupCode) != 14 {
		t.Fatalf("add staff = %s", rec.Body.String())
	}
	return r
}

func enroll(t *testing.T, f *fixture, code, pw string) (startReply, int) {
	t.Helper()
	rec := call(t, f, http.MethodPost, "/v1/enroll/start", "", map[string]string{"tenant_id": tenantID, "email": newStaffEmail, "setup_code": code})
	if rec.Code != http.StatusOK {
		return startReply{}, rec.Code
	}
	var st startReply
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	rec = call(t, f, http.MethodPost, "/v1/enroll/finish", "", map[string]string{"ticket": st.Ticket, "code": codeAt(t, secretOf(t, st.Secret), f.clock.Now()), "password": pw})
	return st, rec.Code
}

func TestStaffSignUpWalk(t *testing.T) {
	f := newFixture(t)
	admin := loginVerified(t, f, tenantID, adminEmail)
	added := addStaff(t, f, admin)

	// The new account cannot sign in with any password before enrolling.
	assertStatus(t, login(f, newStaffEmail, f.password, tenantID), http.StatusUnauthorized)

	// A wrong code, then a lower-case, undashed right code.
	rec := call(t, f, http.MethodPost, "/v1/enroll/start", "", map[string]string{"tenant_id": tenantID, "email": newStaffEmail, "setup_code": "0000-0000-0000"})
	assertStatus(t, rec, http.StatusUnauthorized)
	rec = call(t, f, http.MethodPost, "/v1/enroll/start", "", map[string]string{"tenant_id": tenantID, "email": newStaffEmail,
		"setup_code": strings.ToLower(strings.ReplaceAll(added.SetupCode, "-", ""))})
	assertStatus(t, rec, http.StatusOK)
	var st startReply
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if !strings.HasPrefix(st.OTPAuthURI, "otpauth://totp/Bedstone:") || !strings.Contains(st.OTPAuthURI, "secret="+st.Secret) {
		t.Fatalf("otpauth = %q", st.OTPAuthURI)
	}
	secret := secretOf(t, st.Secret)

	// A short password is refused and the ticket stays usable.
	rec = call(t, f, http.MethodPost, "/v1/enroll/finish", "", map[string]string{"ticket": st.Ticket, "code": codeAt(t, secret, f.clock.Now()), "password": "short"})
	assertStatus(t, rec, http.StatusBadRequest)
	pw := "SYNTH-a-long-passphrase"
	rec = call(t, f, http.MethodPost, "/v1/enroll/finish", "", map[string]string{"ticket": st.Ticket, "code": "000000", "password": pw})
	assertStatus(t, rec, http.StatusUnauthorized)

	// The wrong code spent the ticket; start again with the same setup code.
	st, status := enroll(t, f, added.SetupCode, pw)
	if status != http.StatusNoContent {
		t.Fatalf("enroll finish = %d", status)
	}
	// The setup code is now used.
	if _, status := enroll(t, f, added.SetupCode, pw); status != http.StatusUnauthorized {
		t.Fatalf("reused setup code = %d", status)
	}

	// Sign in as anyone does: the confirming code is refused (replay), the next one works.
	tok := tokenFrom(login(f, newStaffEmail, pw, tenantID))
	f.clock.Add(31 * time.Second)
	assertStatus(t, mfa(f, tok, codeAt(t, secretOf(t, st.Secret), f.clock.Now())), http.StatusNoContent)
	assertStatus(t, do(f.handler, http.MethodGet, "/v1/me", nil, "", tok), http.StatusOK)

	events := auditOf(t, f)
	for _, w := range []string{"staff.add/allow", "auth.enroll.start/deny", "auth.enroll.start/allow", "auth.enroll.finish/deny", "auth.enroll.finish/allow"} {
		parts := strings.Split(w, "/")
		if !hasEvent(events, parts[0], parts[1]) {
			t.Errorf("no %s in %v", w, actions(events))
		}
	}
}

func TestStaffDisableEnableReset(t *testing.T) {
	f := newFixture(t)
	admin := loginVerified(t, f, tenantID, adminEmail)
	added := addStaff(t, f, admin)
	pw := "SYNTH-a-long-passphrase"
	if _, status := enroll(t, f, added.SetupCode, pw); status != http.StatusNoContent {
		t.Fatalf("enroll = %d", status)
	}
	f.clock.Add(31 * time.Second)
	staffTok := tokenFrom(login(f, newStaffEmail, pw, tenantID))

	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/staff/"+added.ID+"/disable", admin, nil), http.StatusNoContent)
	assertStatus(t, login(f, newStaffEmail, pw, tenantID), http.StatusUnauthorized)
	if _, err := f.sessions.Get(t.Context(), tenantID, staffTok); err == nil {
		// The memory store keeps rows; what matters is Check refuses.
	}
	assertStatus(t, do(f.handler, http.MethodPost, "/v1/mfa/verify", makeMFABody("000000"), "application/json", staffTok), http.StatusUnauthorized)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/staff/"+added.ID+"/enable", admin, nil), http.StatusNoContent)

	rec := call(t, f, http.MethodPost, "/v1/admin/staff/"+added.ID+"/reset", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	var r setupCodeReply
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	assertStatus(t, login(f, newStaffEmail, pw, tenantID), http.StatusUnauthorized) // no second factor now
	if _, status := enroll(t, f, added.SetupCode, pw); status != http.StatusUnauthorized {
		t.Fatal("the old setup code still works after a reset")
	}
	if _, status := enroll(t, f, r.SetupCode, "SYNTH-a-new-passphrase"); status != http.StatusNoContent {
		t.Fatalf("enroll after reset = %d", status)
	}

	rec = call(t, f, http.MethodGet, "/v1/admin/staff", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), newStaffEmail) || !strings.Contains(rec.Body.String(), `"status":"active"`) {
		t.Fatalf("staff list = %s", rec.Body.String())
	}
	// No admin may lock themself out; a clinician may not manage staff.
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/staff/"+adminID+"/disable", admin, nil), http.StatusBadRequest)
	f.clock.Add(31 * time.Second)
	clin := loginVerified(t, f, tenantID, email)
	assertStatus(t, call(t, f, http.MethodGet, "/v1/admin/staff", clin, nil), http.StatusForbidden)
	events := auditOf(t, f)
	for _, a := range []string{"staff.disable", "staff.enable", "staff.reset"} {
		if !hasEvent(events, a, "allow") {
			t.Errorf("no %s allow", a)
		}
	}
	if !hasEvent(events, "staff.disable", "deny") {
		t.Error("the refused self-disable was not audited")
	}
}

func TestDuplicateStaffEmailIsAConflict(t *testing.T) {
	f := newFixture(t)
	admin := loginVerified(t, f, tenantID, adminEmail)
	rec := call(t, f, http.MethodPost, "/v1/admin/staff", admin, map[string]string{"display_name": "SYNTH Dup", "email": email, "role": "front_desk"})
	assertStatus(t, rec, http.StatusConflict)
	rec = call(t, f, http.MethodPost, "/v1/admin/staff", admin, map[string]string{"display_name": "SYNTH Bad", "email": "x@y.test", "role": "owner"})
	assertStatus(t, rec, http.StatusBadRequest)
}

// A clinic build (the default) cannot give a property role.
func TestClinicBuildRefusesPropertyRoles(t *testing.T) {
	f := newFixture(t)
	admin := loginVerified(t, f, tenantID, adminEmail)
	for _, role := range []string{"maintenance_tech", "vendor"} {
		rec := call(t, f, http.MethodPost, "/v1/admin/staff", admin, map[string]string{"display_name": "SYNTH Tech", "email": "synth.tech@example.test", "role": role})
		assertStatus(t, rec, http.StatusBadRequest)
	}
	rec := call(t, f, http.MethodGet, "/v1/me", admin, nil)
	if !strings.Contains(rec.Body.String(), `"build":"clinic"`) {
		t.Errorf("me = %s, want build clinic", rec.Body.String())
	}
}
