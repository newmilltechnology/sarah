package fieldweb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/uploads"
)

type fx struct {
	f       *Field
	now     time.Time
	clinic  string
	pw      string
	secrets map[string][]byte
	audits  *audit.MemoryStore
}

const host = "portal.synth.test"

func mustID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newFx(t *testing.T) *fx {
	t.Helper()
	x := &fx{now: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), clinic: mustID(t), secrets: map[string][]byte{}, audits: audit.NewMemoryStore()}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	pwb := make([]byte, 16)
	_, _ = rand.Read(pwb)
	x.pw = base64.RawURLEncoding.EncodeToString(pwb)
	hash, err := password.Hash(x.pw)
	if err != nil {
		t.Fatal(err)
	}
	us := users.NewMemoryStore()
	for email, role := range map[string]authz.Role{
		"synth.tech@example.test": authz.RoleMaintenanceTech, "synth.vendor@example.test": authz.RoleVendor,
		"synth.admin@example.test": authz.RoleAdmin, "synth.clin@example.test": authz.RoleClinician,
	} {
		id := mustID(t)
		secret, _ := totp.NewSecret()
		x.secrets[email] = secret
		enc, err := fieldcrypt.Seal(key, secret, fieldcrypt.TOTPSecretAAD(x.clinic, id))
		if err != nil {
			t.Fatal(err)
		}
		if err := us.Create(context.Background(), users.User{ID: id, TenantID: x.clinic, Email: email, DisplayName: "SYNTH",
			Role: role, PasswordHash: hash, TOTPSecretEnc: enc, MFAEnabled: true, Synthetic: true}); err != nil {
			t.Fatal(err)
		}
	}
	clock := func() time.Time { return x.now }
	blobs, _ := uploads.NewBlobs(t.TempDir(), key)
	files, _ := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(x.audits), clock)
	allow := func(context.Context, authz.Actor, string) error { return nil }
	if err := files.Register(uploads.Kind{Module: "synthmodule", Name: "photo", MaxBytes: 1 << 20, Types: []string{"image/jpeg"},
		MayUpload: allow, MayRead: allow, Attached: func(context.Context, authz.Actor, string, uploads.File) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	x.f, err = New(Deps{Users: us, Sessions: session.NewManager(session.NewMemoryStore(), clock), Audit: audit.NewWriter(x.audits),
		FieldKey: key, Files: files, ClinicID: x.clinic, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func (x *fx) req(method, path, cookie string, body []byte, ct string, origin bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://"+host+path, bytes.NewReader(body))
	r.Host = host
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	if origin {
		r.Header.Set("Origin", "https://"+host)
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	}
	w := httptest.NewRecorder()
	x.f.ServeHTTP(w, r)
	return w
}

func (x *fx) signin(t *testing.T, email, pw, code string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"email": {email}, "password": {pw}, "code": {code}}
	return x.req(http.MethodPost, "/portal/field/signin", "", []byte(form.Encode()), "application/x-www-form-urlencoded", true)
}

func (x *fx) code(t *testing.T, email string) string {
	t.Helper()
	c, err := totp.Generate(x.secrets[email], x.now, 6, totp.SHA1)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func cookieOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == CookieName && c.Value != "" {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" {
				t.Fatalf("cookie flags %+v", c)
			}
			return c.Value
		}
	}
	t.Fatalf("no session cookie (status %d)", w.Code)
	return ""
}

func TestFieldSignInAndPages(t *testing.T) {
	x := newFx(t)
	var saw authz.Actor
	if err := x.f.Handle("GET /portal/field/synthmodule/jobs", func(w http.ResponseWriter, r *http.Request, a authz.Actor) {
		saw = a
		_, _ = w.Write([]byte("SYNTH jobs"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := x.f.SetHome("/portal/field/synthmodule/jobs"); err != nil {
		t.Fatal(err)
	}
	// Not signed in: a page sends you to sign in.
	if w := x.req(http.MethodGet, "/portal/field/synthmodule/jobs", "", nil, "", false); w.Code != http.StatusSeeOther {
		t.Fatalf("no session = %d", w.Code)
	}
	w := x.signin(t, "synth.tech@example.test", x.pw, x.code(t, "synth.tech@example.test"))
	tok := cookieOf(t, w)
	if loc := w.Header().Get("Location"); loc != Prefix {
		t.Fatalf("after sign-in to %q", loc)
	}
	if w := x.req(http.MethodGet, "/portal/field/", tok, nil, "", false); w.Header().Get("Location") != "/portal/field/synthmodule/jobs" {
		t.Fatalf("home = %q", w.Header().Get("Location"))
	}
	if w := x.req(http.MethodGet, "/portal/field/synthmodule/jobs", tok, nil, "", false); w.Code != http.StatusOK || saw.Role != authz.RoleMaintenanceTech || !saw.MFAVerified {
		t.Fatalf("page = %d, actor %+v", w.Code, saw)
	}
	// The same code cannot sign in twice.
	if w := x.signin(t, "synth.tech@example.test", x.pw, x.code(t, "synth.tech@example.test")); w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed code = %d", w.Code)
	}
	// Sign out ends the session.
	if w := x.req(http.MethodPost, "/portal/field/signout", tok, nil, "", true); w.Code != http.StatusSeeOther {
		t.Fatalf("signout = %d", w.Code)
	}
	if w := x.req(http.MethodGet, "/portal/field/synthmodule/jobs", tok, nil, "", false); w.Code != http.StatusSeeOther {
		t.Fatalf("after signout = %d", w.Code)
	}
}

func TestFieldRefusals(t *testing.T) {
	x := newFx(t)
	for _, email := range []string{"synth.admin@example.test", "synth.clin@example.test"} {
		if w := x.signin(t, email, x.pw, x.code(t, email)); w.Code != http.StatusUnauthorized {
			t.Errorf("%s signed in on the portal: %d", email, w.Code)
		}
	}
	if w := x.signin(t, "synth.vendor@example.test", x.pw, "000000"); w.Code != http.StatusUnauthorized {
		t.Errorf("wrong code = %d", w.Code)
	}
	// No Origin header: refused before anything else.
	form := url.Values{"email": {"synth.vendor@example.test"}, "password": {x.pw}, "code": {x.code(t, "synth.vendor@example.test")}}
	if w := x.req(http.MethodPost, "/portal/field/signin", "", []byte(form.Encode()), "application/x-www-form-urlencoded", false); w.Code != http.StatusForbidden {
		t.Errorf("no origin = %d", w.Code)
	}
	// Lockout after five failures, even with the right details.
	for i := 0; i < maxFailures; i++ {
		x.signin(t, "synth.vendor@example.test", "SYNTH-wrong", "000000")
	}
	if w := x.signin(t, "synth.vendor@example.test", x.pw, x.code(t, "synth.vendor@example.test")); w.Code != http.StatusTooManyRequests {
		t.Errorf("after lockout = %d", w.Code)
	}
	x.now = x.now.Add(failureWindow + time.Minute)
	if w := x.signin(t, "synth.vendor@example.test", x.pw, x.code(t, "synth.vendor@example.test")); w.Code != http.StatusSeeOther {
		t.Errorf("after the window = %d", w.Code)
	}
	evs, _ := x.audits.All(context.Background(), x.clinic)
	var fails int
	for _, e := range evs {
		if e.Action == "field.signin.fail" {
			fails++
		}
	}
	if fails < 3 {
		t.Errorf("failed sign-ins audited %d times", fails)
	}
	for _, bad := range []string{"GET /portal/field/signin/x", "GET /portal/field/uploads/x", "GET /portal/other/x", "DELETE /portal/field/m/x", "GET /portal/field/Bad/x"} {
		if err := x.f.Handle(bad, func(http.ResponseWriter, *http.Request, authz.Actor) {}); err == nil {
			t.Errorf("Handle(%q) accepted", bad)
		}
	}
}

func TestFieldUpload(t *testing.T) {
	x := newFx(t)
	tok := cookieOf(t, x.signin(t, "synth.tech@example.test", x.pw, x.code(t, "synth.tech@example.test")))
	data := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte("SYNTH"), 1000)...)
	h := sha256.Sum256(data)
	start, _ := json.Marshal(map[string]any{"module": "synthmodule", "kind": "photo", "ref": "SYNTH-job", "content_type": "image/jpeg", "size": len(data), "sha256": hex.EncodeToString(h[:])})
	if w := x.req(http.MethodPost, "/portal/field/uploads", "", start, "application/json", true); w.Code != http.StatusUnauthorized {
		t.Fatalf("upload without session = %d", w.Code)
	}
	w := x.req(http.MethodPost, "/portal/field/uploads", tok, start, "application/json", true)
	if w.Code != http.StatusCreated {
		t.Fatalf("start = %d %s", w.Code, w.Body.String())
	}
	var st struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if w := x.req(http.MethodPut, "/portal/field/uploads/"+st.ID+"/chunks/"+strconv.Itoa(0), tok, data, "application/octet-stream", true); w.Code != http.StatusNoContent {
		t.Fatalf("chunk = %d", w.Code)
	}
	if w := x.req(http.MethodPost, "/portal/field/uploads/"+st.ID+"/finish", tok, nil, "", true); w.Code != http.StatusOK {
		t.Fatalf("finish = %d", w.Code)
	}
	if !strings.Contains(x.f.Section().Policy.PermissionsPolicy(), "geolocation=(self)") || !x.f.Section().Policy.ConnectSelf {
		t.Error("the field section does not allow location and same-origin uploads")
	}
}
