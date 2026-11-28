package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const (
	testTenant  = "SYNTH-tenant-073"
	testEmail   = "synth.073@example.test"
	testUserID  = "SYNTH-user-073"
	testRole    = "clinician"
	testDisplay = "SYNTH-Display-073"
)

type requestRecord struct {
	method        string
	path          string
	contentType   string
	authorization string
	body          []byte
}

type recorder struct {
	mu      sync.Mutex
	records []requestRecord
}

func (r *recorder) add(req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, requestRecord{
		method:        req.Method,
		path:          req.URL.Path,
		contentType:   req.Header.Get("Content-Type"),
		authorization: req.Header.Get("Authorization"),
		body:          body,
	})
}

func (r *recorder) snapshot() []requestRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]requestRecord, len(r.records))
	copy(out, r.records)
	return out
}

func findRecord(recs []requestRecord, method, path string) (requestRecord, bool) {
	for _, rec := range recs {
		if rec.method == method && rec.path == path {
			return rec, true
		}
	}
	return requestRecord{}, false
}

func newClientForServer(t *testing.T, h http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	c, err := New(ts.URL, ts.Client())
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	return c, ts
}

func closeConnection(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	_ = conn.Close()
}

func assertNoSecrets(t *testing.T, errs []error, secrets ...string) {
	t.Helper()
	for _, err := range errs {
		if err == nil {
			continue
		}
		for _, s := range secrets {
			if strings.Contains(err.Error(), s) {
				t.Fatal("an error message contains a secret value")
			}
		}
	}
}

func TestNewValidatesBaseURL(t *testing.T) {
	for _, base := range []string{
		"http://127.0.0.1:8443",
		"",
		"https://",
		"https://127.0.0.1:8443/v1",
	} {
		c, err := New(base, nil)
		if err == nil || c != nil {
			t.Fatalf("New accepted invalid base URL %q", base)
		}
	}

	for _, base := range []string{
		"https://127.0.0.1:8443",
		"https://127.0.0.1:8443/",
	} {
		c, err := New(base, nil)
		if err != nil || c == nil {
			t.Fatalf("New rejected valid base URL %q", base)
		}
	}
}

func TestLoginRequestThenMeToken(t *testing.T) {
	const password = "SYNTH-pass-073-login"
	const token = "SYNTH-token-073-login"

	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/login":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
		case "GET /v1/me":
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthenticated"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(Me{
				UserID:      testUserID,
				TenantID:    testTenant,
				Role:        testRole,
				DisplayName: testDisplay,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	mfaRequired, err := c.Login(ctx, testTenant, testEmail, password)
	if err != nil {
		t.Fatal("Login failed")
	}
	if !mfaRequired {
		t.Fatal("Login returned mfa_required false, server said true")
	}

	loginRec, ok := findRecord(rec.snapshot(), http.MethodPost, "/v1/login")
	if !ok {
		t.Fatal("Login did not POST /v1/login")
	}
	if loginRec.contentType != "application/json" {
		t.Fatalf("login Content-Type = %q, want application/json", loginRec.contentType)
	}
	if loginRec.authorization != "" {
		t.Fatal("login request carried an Authorization header")
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(loginRec.body, &fields); err != nil {
		t.Fatal("login body is not valid JSON")
	}
	if len(fields) != 3 {
		t.Fatalf("login body has %d fields, want 3", len(fields))
	}

	var in loginRequest
	if err := json.Unmarshal(loginRec.body, &in); err != nil {
		t.Fatal("login body cannot be decoded")
	}
	if in.TenantID != testTenant || in.Email != testEmail || in.Password != password {
		t.Fatal("login body values do not match the arguments")
	}

	me, err := c.Me(ctx)
	if err != nil {
		t.Fatal("Me failed")
	}
	if me.UserID != testUserID || me.TenantID != testTenant ||
		me.Role != testRole || me.DisplayName != testDisplay {
		t.Fatal("Me fields differ from the server response")
	}

	meRec, ok := findRecord(rec.snapshot(), http.MethodGet, "/v1/me")
	if !ok {
		t.Fatal("Me did not GET /v1/me")
	}
	if meRec.authorization != "Bearer "+token {
		t.Fatal("Me did not send the issued token as Bearer")
	}
}

func TestLoginReturnsMFARequiredFalse(t *testing.T) {
	const password = "SYNTH-pass-073-false"
	const token = "SYNTH-token-073-false"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: false})
	})

	c, _ := newClientForServer(t, h)
	mfaRequired, err := c.Login(context.Background(), testTenant, testEmail, password)
	if err != nil {
		t.Fatal("Login failed")
	}
	if mfaRequired {
		t.Fatal("Login returned mfa_required true, server said false")
	}
}

func TestVerifyMFASendsCodeAndToken(t *testing.T) {
	const password = "SYNTH-pass-073-mfa"
	const token = "SYNTH-token-073-mfa"
	const code = "SYNTH-123456"

	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/login":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
		case "POST /v1/mfa/verify":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	if err := c.VerifyMFA(ctx, code); err != nil {
		t.Fatal("VerifyMFA failed")
	}

	mfaRec, ok := findRecord(rec.snapshot(), http.MethodPost, "/v1/mfa/verify")
	if !ok {
		t.Fatal("VerifyMFA did not POST /v1/mfa/verify")
	}
	if mfaRec.contentType != "application/json" {
		t.Fatalf("MFA Content-Type = %q, want application/json", mfaRec.contentType)
	}
	if mfaRec.authorization != "Bearer "+token {
		t.Fatal("VerifyMFA did not send the session token as Bearer")
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(mfaRec.body, &fields); err != nil {
		t.Fatal("MFA body is not valid JSON")
	}
	if len(fields) != 1 {
		t.Fatalf("MFA body has %d fields, want 1", len(fields))
	}

	var in mfaRequest
	if err := json.Unmarshal(mfaRec.body, &in); err != nil {
		t.Fatal("MFA body cannot be decoded")
	}
	if in.Code != code {
		t.Fatal("MFA body does not carry the supplied code")
	}
}

func TestMeDecodesAllFields(t *testing.T) {
	const password = "SYNTH-pass-073-me"
	const token = "SYNTH-token-073-me"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(Me{
			UserID:      testUserID,
			TenantID:    testTenant,
			Role:        testRole,
			DisplayName: testDisplay,
		})
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	me, err := c.Me(ctx)
	if err != nil {
		t.Fatal("Me failed")
	}
	if me.UserID != testUserID || me.TenantID != testTenant ||
		me.Role != testRole || me.DisplayName != testDisplay {
		t.Fatal("Me fields differ from the server response")
	}
}

func TestMeRequiresDisplayName(t *testing.T) {
	const password = "SYNTH-pass-073-me-missing"
	const token = "SYNTH-token-073-me-missing"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"user_id":   testUserID,
			"tenant_id": testTenant,
			"role":      testRole,
		})
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	if _, err := c.Me(ctx); err == nil {
		t.Fatal("Me accepted a response without display_name")
	}
}

func TestMeDecodesWords(t *testing.T) {
	const password = "SYNTH-pass-675-me-words"
	const token = "SYNTH-token-675-me-words"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"user_id":"` + testUserID + `","tenant_id":"` + testTenant +
			`","role":"` + testRole + `","display_name":"` + testDisplay +
			`","build":"clinic","words":{"one":"SYNTH one","many":"SYNTH many","former":"SYNTH former","inactive":"SYNTH inactive"}}`))
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	me, err := c.Me(ctx)
	if err != nil {
		t.Fatal("Me failed")
	}
	for k, want := range map[string]string{"one": "SYNTH one", "many": "SYNTH many", "former": "SYNTH former", "inactive": "SYNTH inactive"} {
		if me.Words[k] != want {
			t.Fatalf("Me words = %v; want %q under %q", me.Words, want, k)
		}
	}
}

func TestAPIError401MFARequired(t *testing.T) {
	const password = "SYNTH-pass-073-401"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"mfa_required"}`))
	})

	c, _ := newClientForServer(t, h)
	_, err := c.Login(context.Background(), testTenant, testEmail, password)
	if err == nil {
		t.Fatal("Login returned no error for a 401")
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatal("401 error is not an *APIError")
	}
	if ae.Status != http.StatusUnauthorized || ae.Code != "mfa_required" {
		t.Fatalf("APIError = %+v", ae)
	}
}

func TestAPIError500NonJSON(t *testing.T) {
	const password = "SYNTH-pass-073-500"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("not json"))
	})

	c, _ := newClientForServer(t, h)
	_, err := c.Login(context.Background(), testTenant, testEmail, password)
	if err == nil {
		t.Fatal("Login returned no error for a 500")
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatal("500 error is not an *APIError")
	}
	if ae.Status != http.StatusInternalServerError || ae.Code != "" {
		t.Fatalf("APIError = %+v", ae)
	}
}

func TestLogoutClearsTokenAndMeNoRequest(t *testing.T) {
	const password = "SYNTH-pass-073-logout"
	const token = "SYNTH-token-073-logout"

	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/login":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
		case "POST /v1/logout":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/me":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(Me{
				UserID:      testUserID,
				TenantID:    testTenant,
				Role:        testRole,
				DisplayName: testDisplay,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal("Logout failed")
	}
	if _, err := c.Me(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("Me after Logout did not return ErrNotSignedIn")
	}
	for _, record := range rec.snapshot() {
		if record.method == http.MethodGet && record.path == "/v1/me" {
			t.Fatal("Me made a request after Logout")
		}
	}
}

func TestLogoutClearsTokenOn500(t *testing.T) {
	const password = "SYNTH-pass-073-logout-500"
	const token = "SYNTH-token-073-logout-500"

	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/login":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token, MFARequired: true})
		case "POST /v1/logout":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"internal"}`))
		case "GET /v1/me":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(Me{
				UserID:      testUserID,
				TenantID:    testTenant,
				Role:        testRole,
				DisplayName: testDisplay,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	if _, err := c.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("Login failed")
	}
	err := c.Logout(ctx)
	if err == nil {
		t.Fatal("Logout returned no error for a 500")
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatal("Logout 500 error is not an *APIError")
	}
	if ae.Status != http.StatusInternalServerError || ae.Code != "internal" {
		t.Fatalf("APIError = %+v", ae)
	}
	if _, err := c.Me(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("Me after a 500 Logout did not return ErrNotSignedIn")
	}
	for _, record := range rec.snapshot() {
		if record.method == http.MethodGet && record.path == "/v1/me" {
			t.Fatal("Me made a request after Logout")
		}
	}
}

func TestUnsignedRequestsDoNotHitServer(t *testing.T) {
	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.WriteHeader(http.StatusNotFound)
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()
	const code = "SYNTH-123456"

	var errs []error
	errs = append(errs, c.VerifyMFA(ctx, code))
	if _, err := c.Me(ctx); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, c.Logout(ctx))

	for _, err := range errs {
		if !errors.Is(err, ErrNotSignedIn) {
			t.Fatal("unsigned request did not return ErrNotSignedIn")
		}
	}
	if len(rec.snapshot()) != 0 {
		t.Fatal("unsigned requests made server requests")
	}
}

func TestResponseBodyTooLarge(t *testing.T) {
	const password = "SYNTH-pass-073-large"

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("a", maxResponseBytes+1)))
	})

	c, _ := newClientForServer(t, h)
	_, err := c.Login(context.Background(), testTenant, testEmail, password)
	if err == nil {
		t.Fatal("Login accepted a response body over 64 KiB")
	}
	if _, err := c.Me(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("Login left a token after an oversized response")
	}
}

func TestLoginEmptyTokenFailsAndSignsOut(t *testing.T) {
	const password = "SYNTH-pass-073-empty"

	var rec recorder
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"","mfa_required":true}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	c, _ := newClientForServer(t, h)
	ctx := context.Background()

	_, err := c.Login(ctx, testTenant, testEmail, password)
	if err == nil {
		t.Fatal("Login accepted a 2xx response with an empty token")
	}
	if _, err := c.Me(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("Me after an empty-token login did not return ErrNotSignedIn")
	}
	for _, record := range rec.snapshot() {
		if record.method == http.MethodGet && record.path == "/v1/me" {
			t.Fatal("Me made a request after an empty-token login")
		}
	}
}

func TestErrorsDoNotContainSecrets(t *testing.T) {
	const password = "SYNTH-pass-073-secrets"
	const token = "SYNTH-token-073-secrets"
	const code = "SYNTH-123456"
	ctx := context.Background()

	var errs []error

	h1 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthenticated"}`))
	})
	c1, _ := newClientForServer(t, h1)
	if _, err := c1.Login(ctx, testTenant, testEmail, password); err == nil {
		t.Fatal("expected a login error")
	} else {
		errs = append(errs, err)
	}

	h2 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"` + token + `","mfa_required":true}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"mfa_required"}`))
	})
	c2, _ := newClientForServer(t, h2)
	if _, err := c2.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("setup login failed")
	}
	if err := c2.VerifyMFA(ctx, code); err == nil {
		t.Fatal("expected an MFA error")
	} else {
		errs = append(errs, err)
	}

	h3 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"` + token + `","mfa_required":true}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal"}`))
	})
	c3, _ := newClientForServer(t, h3)
	if _, err := c3.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("setup login failed")
	}
	if _, err := c3.Me(ctx); err == nil {
		t.Fatal("expected a Me error")
	} else {
		errs = append(errs, err)
	}

	h4 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"` + token + `","mfa_required":true}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"user_id":"` + testUserID + `","tenant_id":"` + testTenant + `","role":"` + testRole + `"}`))
	})
	c4, _ := newClientForServer(t, h4)
	if _, err := c4.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("setup login failed")
	}
	if _, err := c4.Me(ctx); err == nil {
		t.Fatal("expected a missing-field error")
	} else {
		errs = append(errs, err)
	}

	h5 := http.HandlerFunc(closeConnection)
	c5, _ := newClientForServer(t, h5)
	if _, err := c5.Login(ctx, testTenant, testEmail, password); err == nil {
		t.Fatal("expected a transport error from a closed connection")
	} else {
		errs = append(errs, err)
	}

	h6 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"` + token + `","mfa_required":true}`))
			return
		}
		closeConnection(w, r)
	})
	c6, _ := newClientForServer(t, h6)
	if _, err := c6.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("setup login failed")
	}
	if err := c6.VerifyMFA(ctx, code); err == nil {
		t.Fatal("expected a transport error from a closed connection")
	} else {
		errs = append(errs, err)
	}

	h7 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"token":"` + token + `","mfa_required":true}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal"}`))
	})
	c7, _ := newClientForServer(t, h7)
	if _, err := c7.Login(ctx, testTenant, testEmail, password); err != nil {
		t.Fatal("setup login failed")
	}
	if err := c7.Logout(ctx); err == nil {
		t.Fatal("expected a logout error")
	} else {
		errs = append(errs, err)
	}

	assertNoSecrets(t, errs, password, token, code)
}

// switchesServer answers POST /v1/login with token and GET
// /v1/admin/switches with status and body when the bearer token matches.
func switchesServer(rec *recorder, token string, status int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/login":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token})
		case "GET /v1/admin/switches":
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthenticated"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func signedInSwitchesClient(t *testing.T, rec *recorder, token string, status int, body string) *Client {
	t.Helper()
	c, _ := newClientForServer(t, switchesServer(rec, token, status, body))
	if _, err := c.Login(context.Background(), testTenant, testEmail, "SYNTH-pass-671"); err != nil {
		t.Fatal("Login failed")
	}
	return c
}

// switchesBody is a valid answer with every level full except those named in
// lower.
func switchesBody(hipaa bool, lower ...string) string {
	levels := map[string]string{}
	for _, n := range switchNames {
		levels[n] = "full"
	}
	for _, n := range lower {
		levels[n] = "lower"
	}
	b, _ := json.Marshal(map[string]any{"hipaa_covered": hipaa, "switches": levels})
	return string(b)
}

func TestSwitchesAllFullHIPAA(t *testing.T) {
	const token = "SYNTH-token-671-full"
	var rec recorder
	c := signedInSwitchesClient(t, &rec, token, http.StatusOK, switchesBody(true))
	got, err := c.Switches(context.Background())
	if err != nil {
		t.Fatalf("Switches failed: %v", err)
	}
	if !got.HIPAACovered {
		t.Error("HIPAACovered = false; want true")
	}
	if len(got.Levels) != 7 {
		t.Fatalf("got %d levels; want 7", len(got.Levels))
	}
	for i, want := range []string{"mfa", "idle_logoff", "audit_reads", "min_necessary", "break_glass_review", "retention", "notification_content"} {
		if got.Levels[i].Name != want || got.Levels[i].Lower {
			t.Errorf("level %d = %+v; want %s, full", i, got.Levels[i], want)
		}
	}

	r, ok := findRecord(rec.snapshot(), http.MethodGet, "/v1/admin/switches")
	if !ok {
		t.Fatal("Switches did not GET /v1/admin/switches")
	}
	if r.authorization != "Bearer "+token {
		t.Fatal("Switches did not send the issued token as Bearer")
	}
	if len(r.body) != 0 || r.contentType != "" {
		t.Error("Switches sent a request body")
	}
}

func TestSwitchesRetentionLowerNotHIPAA(t *testing.T) {
	var rec recorder
	c := signedInSwitchesClient(t, &rec, "SYNTH-token-671-ret", http.StatusOK, switchesBody(false, "retention"))
	got, err := c.Switches(context.Background())
	if err != nil {
		t.Fatalf("Switches failed: %v", err)
	}
	if got.HIPAACovered {
		t.Error("HIPAACovered = true; want false")
	}
	for _, l := range got.Levels {
		if l.Lower != (l.Name == "retention") {
			t.Errorf("level %s Lower = %v", l.Name, l.Lower)
		}
	}
}

func TestSwitchesWithoutTokenSendsNothing(t *testing.T) {
	var rec recorder
	c, _ := newClientForServer(t, switchesServer(&rec, "SYNTH-token-671-none", http.StatusOK, switchesBody(true)))
	if _, err := c.Switches(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Switches without a token = %v; want ErrNotSignedIn", err)
	}
	if n := len(rec.snapshot()); n != 0 {
		t.Fatalf("the server saw %d requests; want none", n)
	}
}

func TestSwitchesAPIErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusUnauthorized, "mfa_required"},
		{http.StatusForbidden, "forbidden"},
	} {
		var rec recorder
		c := signedInSwitchesClient(t, &rec, "SYNTH-token-671-err", tc.status, `{"error":"`+tc.code+`"}`)
		_, err := c.Switches(context.Background())
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("status %d: error = %v; want *APIError", tc.status, err)
		}
		if apiErr.Status != tc.status || apiErr.Code != tc.code {
			t.Errorf("status %d: APIError = %+v", tc.status, apiErr)
		}
	}
}

func TestSwitchesMalformedBodies(t *testing.T) {
	const token = "SYNTH-token-671-bad"
	full := `"mfa":"full","idle_logoff":"full","audit_reads":"full","min_necessary":"full","break_glass_review":"full","retention":"full"`
	cases := map[string]string{
		"missing name":          `{"hipaa_covered":true,"switches":{` + full + `}}`,
		"extra name":            `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":"full","SYNTH_extra":"full"}}`,
		"unknown level string":  `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":"middle"}}`,
		"number 0 level":        `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":0}}`,
		"number 1 level":        `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":1}}`,
		"number 2 level":        `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":2}}`,
		"number -1 level":       `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":-1}}`,
		"number 0.5 level":      `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":0.5}}`,
		"null level":            `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":null}}`,
		"upper-case level":      `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":"FULL"}}`,
		"duplicate name":        `{"hipaa_covered":true,"switches":{` + full + `,"notification_content":"full","mfa":"lower"}}`,
		"missing hipaa_covered": `{"switches":{` + full + `,"notification_content":"full"}}`,
		"hipaa_covered string":  `{"hipaa_covered":"true","switches":{` + full + `,"notification_content":"full"}}`,
		"hipaa_covered null":    `{"hipaa_covered":null,"switches":{` + full + `,"notification_content":"full"}}`,
		"missing switches":      `{"hipaa_covered":true}`,
		"switches null":         `{"hipaa_covered":true,"switches":null}`,
		"not an object":         `[true]`,
		"null body":             `null`,
		"trailing data":         switchesBody(true) + `{}`,
		"empty body":            ``,
	}
	var errs []error
	for name, body := range cases {
		var rec recorder
		c := signedInSwitchesClient(t, &rec, token, http.StatusOK, body)
		got, err := c.Switches(context.Background())
		if err == nil || err.Error() != "coreclient: switches: invalid response" {
			t.Errorf("%s: error = %v; want the invalid response error", name, err)
		}
		if got.HIPAACovered || got.Levels != nil {
			t.Errorf("%s: partial result %+v", name, got)
		}
		errs = append(errs, err)
	}
	assertNoSecrets(t, errs, token)
}
