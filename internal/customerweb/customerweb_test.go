package customerweb

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
)

const host = "portal.synth.test"

type dir struct {
	byAddr map[string]string
	gone   map[string]bool
}

func (d *dir) Find(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	id, ok := d.byAddr[address]
	return id, ok, nil
}

func (d *dir) Active(ctx context.Context, tenantID, customerID string) (bool, error) {
	return !d.gone[customerID], nil
}

type capture struct{ last string }

func (c *capture) Send(ctx context.Context, tenantID, channel, address, text string) error {
	c.last = text
	return nil
}

type fx struct {
	p      *Portal
	now    time.Time
	sent   *capture
	dir    *dir
	audits *audit.MemoryStore
	clinic string
}

func newFx(t *testing.T) *fx {
	t.Helper()
	clinic, _ := ids.NewUUID()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	x := &fx{now: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC), sent: &capture{}, audits: audit.NewMemoryStore(), clinic: clinic,
		dir: &dir{byAddr: map[string]string{"synth.customer@example.test": "SYNTH-cust-1", "+15550000001": "SYNTH-cust-2"}, gone: map[string]bool{}}}
	var err error
	x.p, err = New(Deps{Store: NewMemoryStore(), Directory: x.dir, Sender: x.sent, Audit: audit.NewWriter(x.audits),
		FieldKey: key, ClinicID: clinic, Clock: func() time.Time { return x.now }})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func (x *fx) do(method, path, cookie string, form url.Values, origin bool) *httptest.ResponseRecorder {
	var body []byte
	if form != nil {
		body = []byte(form.Encode())
	}
	r := httptest.NewRequest(method, "https://"+host+path, bytes.NewReader(body))
	r.Host = host
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if origin {
		r.Header.Set("Origin", "https://"+host)
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	}
	w := httptest.NewRecorder()
	x.p.ServeHTTP(w, r)
	return w
}

var codeInText = regexp.MustCompile(`code is ([0-9]{6})\.`)

func (x *fx) ask(t *testing.T, address string) string {
	t.Helper()
	x.sent.last = ""
	w := x.do(http.MethodPost, "/portal/account/signin", "", url.Values{"address": {address}}, true)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "a code is on its way") {
		t.Fatalf("ask = %d", w.Code)
	}
	m := codeInText.FindStringSubmatch(x.sent.last)
	if m == nil {
		return ""
	}
	return m[1]
}

func cookieOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == CookieName && c.Value != "" {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
				t.Fatalf("cookie flags %+v", c)
			}
			return c.Value
		}
	}
	t.Fatalf("no cookie (status %d)", w.Code)
	return ""
}

func TestCustomerSignInWalk(t *testing.T) {
	x := newFx(t)
	var saw Customer
	if err := x.p.Handle("GET /portal/account/property/home", func(w http.ResponseWriter, r *http.Request, who Customer) { saw = who }); err != nil {
		t.Fatal(err)
	}
	if err := x.p.SetHome("/portal/account/property/home"); err != nil {
		t.Fatal(err)
	}
	code := x.ask(t, "SYNTH.Customer@example.test")
	if code == "" {
		t.Fatal("no code sent to a known customer")
	}
	// A second ask within a minute sends nothing new.
	if again := x.ask(t, "synth.customer@example.test"); again != "" {
		t.Fatal("a code was resent inside a minute")
	}
	w := x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"synth.customer@example.test"}, "code": {code}}, true)
	tok := cookieOf(t, w)
	if w := x.do(http.MethodGet, "/portal/account/", tok, nil, false); w.Header().Get("Location") != "/portal/account/property/home" {
		t.Fatalf("home = %q", w.Header().Get("Location"))
	}
	x.do(http.MethodGet, "/portal/account/property/home", tok, nil, false)
	if saw.CustomerID != "SYNTH-cust-1" || saw.TenantID != x.clinic {
		t.Fatalf("page saw %+v", saw)
	}
	// A used code does not work twice.
	if w := x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"synth.customer@example.test"}, "code": {code}}, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("reused code = %d", w.Code)
	}
	// Signing out ends the session, is audited, and clears the cookie.
	w = x.do(http.MethodPost, "/portal/account/signout", tok, nil, true)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("signout = %d", w.Code)
	}
	var cleared bool
	for _, c := range w.Result().Cookies() {
		if c.Name == CookieName && c.Value == "" && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("signout did not clear the cookie")
	}
	evs, _ := x.audits.All(context.Background(), x.clinic)
	var signedOut bool
	for _, e := range evs {
		if e.Action == "customer.signout" && e.ObjectID == "SYNTH-cust-1" && e.Outcome == "allow" {
			signedOut = true
		}
	}
	if !signedOut {
		t.Fatal("signout was not audited")
	}
	// An ended session signs nothing in.
	if w := x.do(http.MethodGet, "/portal/account/property/home", tok, nil, false); w.Code != http.StatusSeeOther {
		t.Fatalf("signed-out session = %d", w.Code)
	}
	// Sign in again: idle for over 30 minutes ends the session.
	x.now = x.now.Add(2 * time.Minute)
	code = x.ask(t, "synth.customer@example.test")
	w = x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"synth.customer@example.test"}, "code": {code}}, true)
	tok = cookieOf(t, w)
	x.now = x.now.Add(SessionIdle + time.Minute)
	if w := x.do(http.MethodGet, "/portal/account/property/home", tok, nil, false); w.Code != http.StatusSeeOther {
		t.Fatalf("idle session = %d", w.Code)
	}
}

func TestCustomerRefusals(t *testing.T) {
	x := newFx(t)
	// An unknown address gets the same page and no message.
	if code := x.ask(t, "synth.stranger@example.test"); code != "" || x.sent.last != "" {
		t.Fatal("a stranger got a code")
	}
	// A phone number works, in any common format.
	code := x.ask(t, "+1 (555) 000-0001")
	if code == "" {
		t.Fatal("no code to a known phone")
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < CodeTries; i++ {
		x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"+15550000001"}, "code": {wrong}}, true)
	}
	// After five wrong tries the code is gone, even the right one.
	if w := x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"+15550000001"}, "code": {code}}, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("after five tries = %d", w.Code)
	}
	// A customer who is no longer active cannot sign in.
	x.now = x.now.Add(2 * time.Minute)
	x.dir.gone["SYNTH-cust-1"] = true
	if code := x.ask(t, "synth.customer@example.test"); code != "" {
		t.Fatal("a former customer got a code")
	}
	// No Origin, no action.
	if w := x.do(http.MethodPost, "/portal/account/signin", "", url.Values{"address": {"synth.customer@example.test"}}, false); w.Code != http.StatusForbidden {
		t.Fatalf("no origin = %d", w.Code)
	}
	// An expired code does not work.
	delete(x.dir.gone, "SYNTH-cust-1")
	x.now = x.now.Add(2 * time.Minute)
	code = x.ask(t, "synth.customer@example.test")
	x.now = x.now.Add(CodeLife + time.Second)
	if w := x.do(http.MethodPost, "/portal/account/verify", "", url.Values{"address": {"synth.customer@example.test"}, "code": {code}}, true); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired code = %d", w.Code)
	}
	evs, _ := x.audits.All(context.Background(), x.clinic)
	for _, e := range evs {
		if strings.Contains(e.ObjectID, "@") || strings.Contains(e.ObjectID, "555") {
			t.Fatalf("an address reached the audit: %+v", e)
		}
	}
	for _, bad := range []string{"GET /portal/account/verify/x", "GET /portal/other/x", "PUT /portal/account/m/x"} {
		if err := x.p.Handle(bad, func(http.ResponseWriter, *http.Request, Customer) {}); err == nil {
			t.Errorf("Handle(%q) accepted", bad)
		}
	}
}

func TestCustomerPagesSayAccount(t *testing.T) {
	x := newFx(t)
	body := strings.ToLower(x.do(http.MethodGet, "/portal/account/signin", "", nil, false).Body.String())
	for _, banned := range []string{"resident", "patient", "tenant", "clinic"} {
		if strings.Contains(body, banned) {
			t.Errorf("the sign-in page says %q", banned)
		}
	}
	if !strings.Contains(body, "account") {
		t.Error("the sign-in page never says account")
	}
}

func TestDevSenderOwnerOnlyFile(t *testing.T) {
	d, err := NewDevSender(filepath.Join(t.TempDir(), "outbox"), nil)
	if err != nil {
		t.Fatal(err)
	}
	clinic, _ := ids.NewUUID()
	if err := d.Send(context.Background(), clinic, ChannelEmail, "synth.customer@example.test", "SYNTH text"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d.dir, clinic+".txt"))
	if err != nil || !strings.Contains(string(b), "SYNTH text") {
		t.Fatalf("outbox = %q, %v", b, err)
	}
	if err := d.Send(context.Background(), "../x", ChannelEmail, "a@b", "t"); err == nil {
		t.Error("a path in the tenant id was accepted")
	}
}
