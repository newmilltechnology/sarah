package portalpages

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/settings"
)

type allowGate struct{}

func (allowGate) Allow(context.Context, authz.Actor, portal.StaffOp, string) (bool, error) {
	return true, nil
}

type harness struct {
	t        *testing.T
	svc      *portal.Service
	purposes *portal.Purposes
	prefix   string // the link pages' path; IntakePrefix, as links were sent before purposes
	store    *portal.MemoryStore
	set      *settings.Settings
	srv      *httptest.Server
	tenant   string
	client   string
	birth    time.Time
	form     portal.Form
	staff    authz.Actor
	// skew moves the link pages' clock ahead of the wall clock, in
	// nanoseconds, so a test can outlast a session.
	skew atomic.Int64
}

// now is the link pages' clock: the wall clock plus skew.
func (h *harness) now() time.Time { return time.Now().Add(time.Duration(h.skew.Load())) }

func newHarness(t *testing.T) *harness {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	store, err := portal.NewMemoryStore(key)
	if err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(portal.Settings()...); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: store, prefix: IntakePrefix, set: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		tenant: portalfixtures.NewID(), client: portalfixtures.NewID(), birth: time.Date(1988, 7, 3, 0, 0, 0, 0, time.UTC)}
	h.staff = authz.Actor{TenantID: h.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	h.setting(portal.SettingEnabled, "true")
	h.svc, err = portal.NewService(portal.Config{Store: store, BirthDates: portalfixtures.BirthDates{h.client: h.birth},
		Gate: allowGate{}, Writer: audit.NewWriter(audit.NewMemoryStore()), Settings: h.set})
	if err != nil {
		t.Fatal(err)
	}
	h.form = portalfixtures.SampleForm(h.tenant, time.Now())
	if err := store.InsertForm(context.Background(), h.form); err != nil {
		t.Fatal(err)
	}
	ps := portalweb.NewServer(nil)
	h.purposes = portal.NewPurposes()
	sections, err := IntakeSections(h.svc, h.purposes, h.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range sections {
		if err := ps.Mount(sec); err != nil {
			t.Fatal(err)
		}
	}
	h.srv = httptest.NewTLSServer(ps)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) setting(key, v string) {
	h.t.Helper()
	if err := h.set.Set(context.Background(), h.tenant, key, v, portalfixtures.NewID(), time.Now()); err != nil {
		h.t.Fatal(err)
	}
}

// link makes a link and returns its page URL and token.
func (h *harness) link() (string, string) {
	h.t.Helper()
	tok, _, err := h.svc.MakeLink(context.Background(), h.staff, h.client, h.form.ID, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.srv.URL + h.prefix + portal.LinkRef(h.tenant, tok), tok
}

// browser is a client with a cookie jar that does not follow redirects.
func (h *harness) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	c := *h.srv.Client()
	c.Jar = jar
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

type resp struct {
	code int
	body string
	hdr  http.Header
}

func do(t *testing.T, c *http.Client, method, u string, form url.Values) resp {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(b), r.Header}
}

func csrfOf(t *testing.T, c *http.Client, u string) string {
	t.Helper()
	pu, _ := url.Parse(u)
	for _, ck := range c.Jar.Cookies(pu) {
		if ck.Name == csrfCookie {
			return ck.Value
		}
	}
	t.Fatal("no csrf cookie")
	return ""
}

func answersForm(csrf string) url.Values {
	v := url.Values{"csrf": {csrf}, "step": {"submit"}}
	for k, a := range portalfixtures.SampleAnswers() {
		v.Set("f_"+k, a)
	}
	return v
}

func TestIntakeHappyPath(t *testing.T) {
	h := newHarness(t)
	u, tok := h.link()
	c := h.browser()
	r := do(t, c, http.MethodGet, u, nil)
	if r.code != 200 || !strings.Contains(r.body, "Date of birth") {
		t.Fatalf("birth page: %d", r.code)
	}
	for k, v := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY"} {
		if r.hdr.Get(k) != v {
			t.Errorf("%s = %q", k, r.hdr.Get(k))
		}
	}
	if csp := r.hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("csp %q", csp)
	}
	sc := strings.Join(r.hdr.Values("Set-Cookie"), "\n")
	for _, want := range []string{"Secure", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(sc, want) {
			t.Errorf("csrf cookie lacks %s", want)
		}
	}
	if strings.Contains(r.body, tok) || strings.Contains(r.body, "<script") || strings.Contains(strings.ToLower(r.body), "new mill") {
		t.Fatal("page carries the token, a script or New Mill branding")
	}
	csrf := csrfOf(t, c, u)

	r = do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-03"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("birth post: %d", r.code)
	}
	sc = strings.Join(r.hdr.Values("Set-Cookie"), "\n")
	if !strings.Contains(sc, sessionCookie) || !strings.Contains(sc, "SameSite=Strict") || !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "Secure") {
		t.Fatal("session cookie flags")
	}
	r = do(t, c, http.MethodGet, u, nil)
	if r.code != 200 || !strings.Contains(r.body, "SYNTH What brings you in?") || !strings.Contains(r.body, "SYNTH Evening") {
		t.Fatalf("form page: %d", r.code)
	}

	// A missing required answer comes back with the answers kept.
	bad := answersForm(csrf)
	bad.Del("f_reason_for_visit")
	r = do(t, c, http.MethodPost, u, bad)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Please answer this question.") || !strings.Contains(r.body, "SYNTH Sam") {
		t.Fatalf("bad answers: %d", r.code)
	}

	r = do(t, c, http.MethodPost, u, answersForm(csrf))
	if r.code != 200 || !strings.Contains(r.body, "Thank you") {
		t.Fatalf("submit: %d", r.code)
	}
	subs, _ := h.store.SubmissionsForClient(context.Background(), h.tenant, h.client)
	if len(subs) != 1 || subs[0].Answers["preferred_name"] != "SYNTH Sam" {
		t.Fatal("submission not stored")
	}
	if r := do(t, c, http.MethodGet, u, nil); r.code != http.StatusNotFound {
		t.Fatalf("used link: %d", r.code)
	}
}

func TestIntakeCSRF(t *testing.T) {
	h := newHarness(t)
	u, _ := h.link()
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	for _, v := range []url.Values{
		{"step": {"birth"}, "birth_date": {"1988-07-03"}},
		{"csrf": {"SYNTH-wrong"}, "step": {"birth"}, "birth_date": {"1988-07-03"}},
	} {
		if r := do(t, c, http.MethodPost, u, v); r.code != http.StatusForbidden {
			t.Fatalf("csrf missing or wrong: %d", r.code)
		}
	}
	// A client with no cookie at all.
	if r := do(t, h.browser(), http.MethodPost, u, url.Values{"csrf": {csrfOf(t, c, u)}, "step": {"birth"}}); r.code != http.StatusForbidden {
		t.Fatalf("no cookie: %d", r.code)
	}
}

func TestIntakeSubmitNeedsBirthSession(t *testing.T) {
	h := newHarness(t)
	u, _ := h.link()
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	r := do(t, c, http.MethodPost, u, answersForm(csrfOf(t, c, u)))
	if r.code != 200 || !strings.Contains(r.body, "Date of birth") {
		t.Fatalf("submit without birth date: %d", r.code)
	}
	if subs, _ := h.store.SubmissionsForClient(context.Background(), h.tenant, h.client); len(subs) != 0 {
		t.Fatal("stored without birth date")
	}
	// A session for one link does not open another.
	do(t, c, http.MethodPost, u, url.Values{"csrf": {csrfOf(t, c, u)}, "step": {"birth"}, "birth_date": {"1988-07-03"}})
	u2, _ := h.link()
	if r := do(t, c, http.MethodGet, u2, nil); !strings.Contains(r.body, "Date of birth") {
		t.Fatal("session crossed links")
	}
}

func TestIntakeWrongBirthLooksLikeAnyFailure(t *testing.T) {
	h := newHarness(t)
	h.setting(portal.SettingLockAfterTries, "3")
	u, _ := h.link()
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	csrf := csrfOf(t, c, u)
	var bodies []string
	for i := 0; i < 5; i++ {
		r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-04"}})
		if r.code != 200 {
			t.Fatalf("try %d: %d", i, r.code)
		}
		bodies = append(bodies, r.body)
	}
	for i := range bodies {
		if bodies[i] != bodies[0] {
			t.Fatal("a locked link answers differently from a wrong date")
		}
	}
	// The right date no longer opens it, and the answer is the same again.
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"1988-07-03"}}); r.body != bodies[0] {
		t.Fatal("locked link opened or answered differently")
	}
	if r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"birth"}, "birth_date": {"not a date"}}); r.body != bodies[0] {
		t.Fatal("bad date answered differently")
	}
}

func TestIntakeBirthCheckOff(t *testing.T) {
	h := newHarness(t)
	h.setting(portal.SettingBirthDateCheck, "false")
	u, _ := h.link()
	c := h.browser()
	r := do(t, c, http.MethodGet, u, nil)
	if !strings.Contains(r.body, "SYNTH What brings you in?") {
		t.Fatal("form not shown with check off")
	}
	if r := do(t, c, http.MethodPost, u, answersForm(csrfOf(t, c, u))); r.code != 200 || !strings.Contains(r.body, "Thank you") {
		t.Fatalf("submit with check off: %d", r.code)
	}
}

func TestIntakeNotFoundWhenOffOrBad(t *testing.T) {
	h := newHarness(t)
	u, tok := h.link()
	c := h.browser()
	unknown, _, _ := portal.NewToken()
	for _, p := range []string{
		IntakePrefix,
		IntakePrefix + "garbage",
		IntakePrefix + tok,
		IntakePrefix + portal.LinkRef(h.tenant, unknown),
		IntakePrefix + portal.LinkRef(portalfixtures.NewID(), tok),
		IntakePrefix + portal.LinkRef(h.tenant, tok) + "/extra",
	} {
		if r := do(t, c, http.MethodGet, h.srv.URL+p, nil); r.code != http.StatusNotFound {
			t.Errorf("%d for a bad path", r.code)
		}
	}
	h.setting(portal.SettingEnabled, "false")
	if r := do(t, c, http.MethodGet, u, nil); r.code != http.StatusNotFound {
		t.Fatalf("portal off: %d", r.code)
	}
	if r := do(t, c, http.MethodPost, u, url.Values{"step": {"birth"}}); r.code != http.StatusNotFound {
		t.Fatalf("portal off, post: %d", r.code)
	}
}

func TestIntakePerLinkLimit(t *testing.T) {
	h := newHarness(t)
	u, _ := h.link()
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	csrf := csrfOf(t, c, u)
	got429 := false
	for i := 0; i < linkPostsLimit+1; i++ {
		r := do(t, c, http.MethodPost, u, url.Values{"csrf": {csrf}, "step": {"bogus"}})
		if r.code == http.StatusTooManyRequests {
			got429 = true
		}
	}
	if !got429 {
		t.Fatal("per-link limit not applied")
	}
}

func TestIntakeBodyLimit(t *testing.T) {
	h := newHarness(t)
	u, _ := h.link()
	c := h.browser()
	do(t, c, http.MethodGet, u, nil)
	v := url.Values{"csrf": {csrfOf(t, c, u)}, "step": {"birth"}, "x": {strings.Repeat("a", maxBodyBytes+1)}}
	if r := do(t, c, http.MethodPost, u, v); r.code != http.StatusBadRequest {
		t.Fatalf("oversize body: %d", r.code)
	}
}
