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
	prefix   string // the link pages' path
	store    *portal.MemoryStore
	set      *settings.Settings
	srv      *httptest.Server
	tenant   string
	client   string
	birth    time.Time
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
	h := &harness{t: t, store: store, prefix: LinkPrefix, set: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		tenant: portalfixtures.NewID(), client: portalfixtures.NewID(), birth: time.Date(1988, 7, 3, 0, 0, 0, 0, time.UTC)}
	h.staff = authz.Actor{TenantID: h.tenant, UserID: portalfixtures.NewID(), Role: authz.RoleAdmin, MFAVerified: true}
	h.setting(portal.SettingEnabled, "true")
	h.purposes = portal.NewPurposes()
	h.svc, err = portal.NewService(portal.Config{Store: store, BirthDates: portalfixtures.BirthDates{h.client: h.birth},
		Gate: allowGate{}, Writer: audit.NewWriter(audit.NewMemoryStore()), Settings: h.set, Purposes: h.purposes})
	if err != nil {
		t.Fatal(err)
	}
	ps := portalweb.NewServer(nil)
	if err := h.purposes.Register(portalfixtures.SynthPurposeDef(nil, nil)); err != nil {
		t.Fatal(err)
	}
	sections := NewLinks(h.svc, h.purposes, h.now).Sections()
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
	p, _ := h.purposes.Lookup(portalfixtures.SynthPurpose)
	tok, _, err := h.svc.MakeLinkFor(context.Background(), h.staff, p, h.client, portalfixtures.NewID(), 0)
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
