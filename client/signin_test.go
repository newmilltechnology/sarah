package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"newmill-platform/client/coreclient"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

const fakePassword = "SYNTH-pass-670-7f3a"
const fakeCode = "SYNTH-123456"

var fakeMe = coreclient.Me{
	UserID:      "SYNTH-user-670",
	TenantID:    "SYNTH-tenant-preview",
	Role:        "SYNTH-clinician",
	DisplayName: "SYNTH-Dana",
}

type loginCall struct {
	tenantID string
	email    string
	password string
}

type fakeAuth struct {
	mfa       bool
	loginErr  error
	verifyErr error
	meErr     error
	logoutErr error
	me        coreclient.Me

	loginCalls  []loginCall
	verifyCalls []string
	meCalls     int
	logoutCalls int
}

func (f *fakeAuth) Login(ctx context.Context, tenantID, email, password string) (bool, error) {
	f.loginCalls = append(f.loginCalls, loginCall{tenantID: tenantID, email: email, password: password})
	if f.loginErr != nil {
		return false, f.loginErr
	}
	return f.mfa, nil
}

func (f *fakeAuth) VerifyMFA(ctx context.Context, code string) error {
	f.verifyCalls = append(f.verifyCalls, code)
	return f.verifyErr
}

func (f *fakeAuth) Me(ctx context.Context) (coreclient.Me, error) {
	f.meCalls++
	if f.meErr != nil {
		return coreclient.Me{}, f.meErr
	}
	return f.me, nil
}

func (f *fakeAuth) Logout(ctx context.Context) error {
	f.logoutCalls++
	return f.logoutErr
}

func signedRequest(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func signinForm(clinic, email, password string) string {
	v := url.Values{}
	v.Set("clinic", clinic)
	v.Set("email", email)
	v.Set("password", password)
	return v.Encode()
}

func codeForm(code string) string {
	v := url.Values{}
	v.Set("code", code)
	return v.Encode()
}

func TestSigninNotSignedIn(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(recs, f)

	for _, path := range []string{"/", "/schedule", "/clients/" + recs[0].ID} {
		rec := signedRequest(h, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("GET %s status = %d, want 303", path, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "/signin" {
			t.Fatalf("GET %s Location = %q, want /signin", path, got)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("GET %s body length = %d, want 0", path, rec.Body.Len())
		}
	}

	rec := signedRequest(h, http.MethodHead, "/", "", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("HEAD / status = %d, want 303", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD / body length = %d, want 0", rec.Body.Len())
	}

	for _, path := range []string{"/ui/workshop.css", "/brand/lockup.svg", "/brand/lockup-reverse.svg"} {
		rec := signedRequest(h, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
	}

	rec = signedRequest(h, http.MethodGet, "/signin", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /signin status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>Bedstone - sign in</title>",
		`<form class="signin" method="post" action="/signin">`,
		`id="clinic"`, `name="clinic"`, `autocomplete="off"`,
		`id="email"`, `name="email"`, `type="email"`, `autocomplete="username"`,
		`id="password"`, `name="password"`, `type="password"`, `autocomplete="current-password"`,
		`>Sign in</button>`,
		`Sign in to your clinic. Synthetic data only.`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/signin missing %q", want)
		}
	}
	if strings.Contains(body, "Signed in as") {
		t.Fatal("/signin shows a signed-in footer")
	}
}

func TestSigninLoginWithMFA(t *testing.T) {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	f := &fakeAuth{mfa: true, me: fakeMe}
	h := newSignedHandler(recs, f)

	clinic := "SYNTH-clinic-670"
	email := "SYNTH-person-670@example.com"

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm(clinic, email, fakePassword), nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signin status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/signin/code" {
		t.Fatalf("POST /signin Location = %q, want /signin/code", got)
	}
	if len(f.loginCalls) != 1 {
		t.Fatalf("Login calls = %d, want 1", len(f.loginCalls))
	}
	call := f.loginCalls[0]
	if call.tenantID != clinic || call.email != email || call.password != fakePassword {
		t.Fatal("Login did not receive the submitted clinic, email and password")
	}

	rec = signedRequest(h, http.MethodGet, "/signin/code", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /signin/code status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>Bedstone - sign in</title>",
		`<form class="signin" method="post" action="/signin/code">`,
		`Enter the 6-digit code from your authenticator app.`,
		`id="code"`, `name="code"`, `inputmode="numeric"`, `autocomplete="one-time-code"`, `maxlength="6"`,
		`>Continue</button>`,
		`<form class="signout" method="post" action="/signout"><button type="submit">Cancel</button></form>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/signin/code missing %q", want)
		}
	}

	rec = signedRequest(h, http.MethodPost, "/signin/code", codeForm(fakeCode), nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signin/code status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/" {
		t.Fatalf("POST /signin/code Location = %q, want /", got)
	}
	if len(f.verifyCalls) != 1 {
		t.Fatalf("VerifyMFA calls = %d, want 1", len(f.verifyCalls))
	}
	if f.verifyCalls[0] != fakeCode {
		t.Fatal("VerifyMFA did not receive the submitted code")
	}
	if f.meCalls != 1 {
		t.Fatalf("Me calls = %d, want 1", f.meCalls)
	}

	rec = signedRequest(h, http.MethodGet, "/", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	signedFooter := `<span class="side-preview">Signed in as ` + fakeMe.DisplayName + `</span><form class="signout" method="post" action="/signout"><button type="submit">Sign out</button></form>`
	if !strings.Contains(body, signedFooter) {
		t.Fatalf("GET / lacks signed-in footer %q", signedFooter)
	}
	if strings.Contains(body, "Preview - no sign-in") {
		t.Fatal("GET / still shows the preview footer")
	}

	for _, path := range []string{"/schedule", "/clients/" + recs[0].ID} {
		rec = signedRequest(h, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Signed in as "+fakeMe.DisplayName) {
			t.Fatalf("GET %s does not show the signed-in name", path)
		}
	}
}

func TestSigninLoginAPIError(t *testing.T) {
	f := &fakeAuth{loginErr: &coreclient.APIError{Status: http.StatusUnauthorized, Code: "invalid_credentials"}}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	clinic := "SYNTH-clinic-670"
	email := "SYNTH-person-670@example.com"
	rec := signedRequest(h, http.MethodPost, "/signin", signinForm(clinic, email, fakePassword), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /signin status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Sign-in failed. Check the details and try again.") {
		t.Fatal("APIError response lacks the failure message")
	}
	if !strings.Contains(body, email) {
		t.Fatal("APIError response does not echo the email value")
	}
	if !strings.Contains(body, clinic) {
		t.Fatal("APIError response does not echo the clinic value")
	}
	if strings.Contains(body, fakePassword) {
		t.Fatal("APIError response echoes the password")
	}
}

func TestSigninLoginTransportError(t *testing.T) {
	f := &fakeAuth{loginErr: errors.New("synthetic network failure")}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /signin status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Cannot reach the server.") {
		t.Fatal("transport error response lacks the message")
	}
}

func TestSigninMissingFields(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	v := url.Values{}
	v.Set("email", "SYNTH-person-670@example.com")
	v.Set("password", fakePassword)
	rec := signedRequest(h, http.MethodPost, "/signin", v.Encode(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /signin status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Fill in all three fields.") {
		t.Fatal("missing field response lacks the message")
	}
	if len(f.loginCalls) != 0 {
		t.Fatalf("Login calls = %d, want 0", len(f.loginCalls))
	}
}

func TestSigninBodyLimit(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", strings.Repeat("a", 5000), nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /signin oversized body status = %d, want 413", rec.Code)
	}
	if len(f.loginCalls) != 0 {
		t.Fatalf("Login calls = %d, want 0", len(f.loginCalls))
	}
}

func TestSigninSecFetchSite(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /signin cross-site status = %d, want 403", rec.Code)
	}
	if len(f.loginCalls) != 0 {
		t.Fatalf("Login calls = %d, want 0", len(f.loginCalls))
	}
}

func TestSigninMethodNotAllowed(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/", "", nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", rec.Code)
	}
}

func TestSigninCodeWithoutWaiting(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodGet, "/signin/code", "", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("GET /signin/code status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/signin" {
		t.Fatalf("GET /signin/code Location = %q, want /signin", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("GET /signin/code body length = %d, want 0", rec.Body.Len())
	}
}

func TestSigninWrongCode(t *testing.T) {
	f := &fakeAuth{mfa: true, me: fakeMe, verifyErr: &coreclient.APIError{Status: http.StatusBadRequest, Code: "invalid_code"}}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signin status = %d, want 303", rec.Code)
	}

	rec = signedRequest(h, http.MethodPost, "/signin/code", codeForm(fakeCode), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /signin/code status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "That code did not work. Try the current one.") {
		t.Fatal("wrong code response lacks the message")
	}
	if f.meCalls != 0 {
		t.Fatalf("Me calls = %d, want 0 after a failed code", f.meCalls)
	}
}

func TestSigninSignOut(t *testing.T) {
	f := &fakeAuth{mfa: false, me: fakeMe, logoutErr: errors.New("synthetic logout failure")}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signin status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/" {
		t.Fatalf("POST /signin Location = %q, want /", got)
	}
	if f.meCalls != 1 {
		t.Fatalf("Me calls = %d, want 1", f.meCalls)
	}

	rec = signedRequest(h, http.MethodPost, "/signout", "", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signout status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/signin" {
		t.Fatalf("POST /signout Location = %q, want /signin", got)
	}
	if f.logoutCalls != 1 {
		t.Fatalf("Logout calls = %d, want 1", f.logoutCalls)
	}

	rec = signedRequest(h, http.MethodGet, "/", "", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("GET / after signout status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/signin" {
		t.Fatalf("GET / after signout Location = %q, want /signin", got)
	}
}

func TestSigninEscapedNames(t *testing.T) {
	escapedMe := coreclient.Me{
		UserID:      "SYNTH-user-670",
		TenantID:    "SYNTH-tenant-preview",
		Role:        "SYNTH-clinician",
		DisplayName: "SYNTH-<b>",
	}
	f := &fakeAuth{mfa: false, me: escapedMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	rec := signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /signin status = %d, want 303", rec.Code)
	}
	body := signedRequest(h, http.MethodGet, "/", "", nil).Body.String()
	if !strings.Contains(body, "Signed in as SYNTH-&lt;b&gt;") {
		t.Fatal("display name was not escaped")
	}
	if strings.Contains(body, "Signed in as SYNTH-<b>") {
		t.Fatal("raw display name appeared in the page")
	}

	f2 := &fakeAuth{loginErr: &coreclient.APIError{Status: http.StatusUnauthorized, Code: "invalid_credentials"}}
	h2 := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f2)
	email := "SYNTH-<b>@example.com"
	rec = signedRequest(h2, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", email, fakePassword), nil)
	body = rec.Body.String()
	if !strings.Contains(body, "SYNTH-&lt;b&gt;@example.com") {
		t.Fatal("email value was not escaped")
	}
	if strings.Contains(body, email) {
		t.Fatal("raw email value appeared in the page")
	}
}

func TestSigninSecurityHeaders(t *testing.T) {
	f := &fakeAuth{me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	cases := []struct {
		method string
		path   string
		body   string
		header map[string]string
		code   int
	}{
		{http.MethodGet, "/", "", nil, http.StatusSeeOther},
		{http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{http.MethodPost, "/", "", nil, http.StatusMethodNotAllowed},
		{http.MethodPost, "/signin", strings.Repeat("a", 5000), nil, http.StatusRequestEntityTooLarge},
	}

	for _, tc := range cases {
		rec := signedRequest(h, tc.method, tc.path, tc.body, tc.header)
		if rec.Code != tc.code {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != wantPolicy {
			t.Fatalf("%s %s CSP = %q, want %q", tc.method, tc.path, got, wantPolicy)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s %s X-Content-Type-Options = %q, want nosniff", tc.method, tc.path, got)
		}
	}
}

func TestSigninSecretsNotEchoed(t *testing.T) {
	f := &fakeAuth{mfa: true, me: fakeMe}
	h := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f)

	responses := []*httptest.ResponseRecorder{}
	responses = append(responses, signedRequest(h, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil))
	responses = append(responses, signedRequest(h, http.MethodGet, "/signin/code", "", nil))
	responses = append(responses, signedRequest(h, http.MethodPost, "/signin/code", codeForm(fakeCode), nil))
	responses = append(responses, signedRequest(h, http.MethodGet, "/", "", nil))
	responses = append(responses, signedRequest(h, http.MethodGet, "/signin", "", nil))

	f2 := &fakeAuth{loginErr: &coreclient.APIError{Status: http.StatusUnauthorized, Code: "invalid_credentials"}}
	h2 := newSignedHandler(clientfixtures.Generate(1, 25, "SYNTH-tenant-preview"), f2)
	responses = append(responses, signedRequest(h2, http.MethodPost, "/signin", signinForm("SYNTH-clinic-670", "SYNTH-person-670@example.com", fakePassword), nil))

	for i, rec := range responses {
		if strings.Contains(rec.Body.String(), fakePassword) {
			t.Fatalf("response %d body contains the password", i)
		}
		if strings.Contains(rec.Body.String(), fakeCode) {
			t.Fatalf("response %d body contains the code", i)
		}
		for name, values := range rec.Header() {
			for _, value := range values {
				if strings.Contains(value, fakePassword) {
					t.Fatalf("response %d header %s contains the password", i, name)
				}
				if strings.Contains(value, fakeCode) {
					t.Fatalf("response %d header %s contains the code", i, name)
				}
			}
		}
	}
}
