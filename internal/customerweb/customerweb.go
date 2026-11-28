// Package customerweb signs customers in on the portal listener with a
// one-time code sent to their email or phone, and serves the pages modules
// register behind that sign-in (queue task 675: one neutral core sign-in
// for any customer, whatever the build; it is the core, so it names no
// industry: page words say "account", never resident or patient).
//
// Customers are not staff: they never get an authz.Actor, and who is a
// customer is the customers module's call, through Directory; the core
// declares the interface and imports no module (custapi.Directory
// satisfies it by shape). A code is six random digits, kept only as an
// HMAC under a key derived from the field key, good for ten minutes and
// five tries; asking for one always gets the same answer, so the form
// cannot be used to find out who is a customer. The session is kept only
// as the SHA-256 of its token, in a __Host- cookie (HttpOnly, Secure,
// SameSite=Strict), with a same-origin check on every unsafe request.
package customerweb

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal/portalweb"
)

// Prefix is everything this package serves.
const Prefix = "/portal/account/"

// CookieName holds the customer session token.
const CookieName = "__Host-bedstone_customer"

// Limits.
const (
	CodeLife        = 10 * time.Minute
	CodeTries       = 5
	ResendGap       = time.Minute
	CodesPerHour    = 5
	SessionIdle     = 30 * time.Minute
	SessionLifetime = 12 * time.Hour
	touchEvery      = time.Minute
	formBytes       = 2048
	maxFailures     = 10 // per address, per failureWindow
	failureWindow   = 15 * time.Minute
)

// Channels a code goes by.
const (
	ChannelEmail = "email"
	ChannelSMS   = "sms"
)

// Directory is who is a customer: the customers module's answer, reached
// through the module context as the directory service it publishes as
// "customers.directory". The core declares this interface and imports no
// module; custapi.Directory satisfies it by shape.
type Directory interface {
	// Find returns the customer a sign-in address belongs to; ok false
	// for anyone else.
	Find(ctx context.Context, tenantID, channel, address string) (customerID string, ok bool, err error)
	// Active reports whether the customer may still sign in.
	Active(ctx context.Context, tenantID, customerID string) (bool, error)
}

// Sender delivers a sign-in code. The text is fixed by this package.
type Sender interface {
	Send(ctx context.Context, tenantID, channel, address, text string) error
}

// Customer is who a page is for.
type Customer struct{ TenantID, CustomerID string }

// Handler is a customer page or action.
type Handler func(w http.ResponseWriter, r *http.Request, who Customer)

// Deps are what the customer pages need.
type Deps struct {
	Store     Store
	Directory Directory
	Sender    Sender
	Audit     *audit.Writer
	FieldKey  []byte // the code HMAC key is derived from it
	ClinicID  string // the one tenant this portal serves
	Clock     func() time.Time
}

// Portal is the customers' part of the portal.
type Portal struct {
	d       Deps
	codeKey []byte
	mux     *http.ServeMux

	mu       sync.Mutex
	home     string
	failures map[string][]time.Time
}

var (
	modulePatternRE = regexp.MustCompile(`^(GET|POST) /portal/account/([a-z][a-z0-9-]*)/[^ ]*$`)
	reserved        = map[string]bool{"signin": true, "verify": true, "signout": true, "static": true}
	codeRE          = regexp.MustCompile(`^[0-9]{6}$`)
	emailRE         = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,190}$`)
	phoneRE         = regexp.MustCompile(`^\+?[0-9]{7,15}$`)
)

// New returns a Portal.
func New(d Deps) (*Portal, error) {
	if d.Store == nil || d.Directory == nil || d.Sender == nil || d.Audit == nil || len(d.FieldKey) != 32 || !ids.IsUUID(d.ClinicID) {
		return nil, errors.New("customerweb: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	key, err := hkdf.Key(sha256.New, d.FieldKey, nil, "newmill customerweb code hmac v1", 32)
	if err != nil {
		return nil, errors.New("customerweb: key")
	}
	p := &Portal{d: d, codeKey: key, mux: http.NewServeMux(), failures: map[string][]time.Time{}}
	p.mux.HandleFunc("GET "+Prefix+"signin", p.signinPage)
	p.mux.HandleFunc("POST "+Prefix+"signin", p.requestCode)
	p.mux.HandleFunc("POST "+Prefix+"verify", p.verify)
	p.mux.HandleFunc("POST "+Prefix+"signout", p.signout)
	p.mux.HandleFunc("GET "+Prefix+"{$}", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		home := p.home
		p.mu.Unlock()
		if _, ok := p.who(r); !ok || home == "" {
			http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, home, http.StatusSeeOther)
	})
	return p, nil
}

// Handle adds a module's page or action under /portal/account/<module>/.
func (p *Portal) Handle(pattern string, h Handler) error {
	m := modulePatternRE.FindStringSubmatch(pattern)
	if m == nil || reserved[m[2]] || h == nil {
		return errors.New("customerweb: pattern not allowed")
	}
	p.mux.Handle(pattern, p.require(h))
	return nil
}

// SetHome names the page a signed-in customer lands on.
func (p *Portal) SetHome(path string) error {
	if !modulePatternRE.MatchString("GET "+path) || strings.ContainsAny(path, "{}") {
		return errors.New("customerweb: home not allowed")
	}
	p.mu.Lock()
	p.home = path
	p.mu.Unlock()
	return nil
}

// Section is what the portal server mounts.
func (p *Portal) Section() portalweb.Section {
	return portalweb.Section{Prefix: Prefix, Handler: p, Policy: portalweb.Policy{ScriptSelf: true, ConnectSelf: true}}
}

// ServeHTTP checks the origin of unsafe requests, then routes.
func (p *Portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.mux.ServeHTTP(w, r)
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Scheme == "https" && u.Host == r.Host
}

func (p *Portal) require(h Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := p.who(r)
		if !ok {
			if r.Method == http.MethodGet {
				http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
				return
			}
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		h(w, r, who)
	})
}

func tokenHash(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}

// who reads the session cookie: live, within the idle and absolute limits,
// and the customer still active.
func (p *Portal) who(r *http.Request) (Customer, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" || len(c.Value) > 128 {
		return Customer{}, false
	}
	ctx := r.Context()
	now := p.d.Clock()
	s, err := p.d.Store.Session(ctx, p.d.ClinicID, tokenHash(c.Value))
	if err != nil {
		return Customer{}, false
	}
	if now.Sub(s.LastSeenAt) > SessionIdle || now.Sub(s.CreatedAt) > SessionLifetime {
		_ = p.d.Store.EndSession(ctx, p.d.ClinicID, s.ID, now)
		return Customer{}, false
	}
	if ok, err := p.d.Directory.Active(ctx, p.d.ClinicID, s.CustomerID); err != nil || !ok {
		return Customer{}, false
	}
	if now.Sub(s.LastSeenAt) >= touchEvery {
		_ = p.d.Store.TouchSession(ctx, p.d.ClinicID, s.ID, now)
	}
	return Customer{TenantID: p.d.ClinicID, CustomerID: s.CustomerID}, true
}

func (p *Portal) audit(ctx context.Context, action, customerID, outcome string) {
	_ = p.d.Audit.Record(ctx, audit.Event{TenantID: p.d.ClinicID, Action: action, ObjectType: "customer",
		ObjectID: customerID, Outcome: outcome, Source: "portal", At: p.d.Clock().UTC()})
}

// channelOf reads an address as an email or a phone number.
func channelOf(address string) (string, string, bool) {
	a := strings.TrimSpace(address)
	if emailRE.MatchString(a) {
		return ChannelEmail, strings.ToLower(a), true
	}
	digits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(a)
	if phoneRE.MatchString(digits) {
		return ChannelSMS, digits, true
	}
	return "", "", false
}

func (p *Portal) limited(key string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	keep := p.failures[key][:0]
	for _, t := range p.failures[key] {
		if now.Sub(t) < failureWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(p.failures, key)
		return false
	}
	p.failures[key] = keep
	return len(keep) >= maxFailures
}

func (p *Portal) fail(key string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failures[key] = append(p.failures[key], now)
}

var pageTmpl = template.Must(template.New("p").Parse(`{{define "signin"}}<h1>Sign in</h1>
<p>Enter the email or mobile number your account is known by. We will send you a code.</p>
<form method="post" action="/portal/account/signin">
<label>Email or mobile number <input type="text" name="address" autocomplete="username" required></label>
<button type="submit">Send me a code</button>
</form>{{end}}
{{define "verify"}}<h1>Enter your code</h1>
{{if .Error}}<p class="error">{{.Error}}</p>{{else}}<p>If we know that address, a code is on its way. It works for 10 minutes.</p>{{end}}
<form method="post" action="/portal/account/verify">
<input type="hidden" name="address" value="{{.Address}}">
<label>Code <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" autocomplete="one-time-code" required></label>
<button type="submit">Sign in</button>
</form>
<form method="post" action="/portal/account/signin"><input type="hidden" name="address" value="{{.Address}}"><button type="submit">Send a new code</button></form>{{end}}`))

type verifyView struct{ Address, Error string }

func render(w http.ResponseWriter, status int, name, title string, v any) {
	var b strings.Builder
	_ = pageTmpl.ExecuteTemplate(&b, name, v)
	_ = portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: template.HTML(b.String())})
}

func (p *Portal) signinPage(w http.ResponseWriter, r *http.Request) {
	render(w, http.StatusOK, "signin", "Sign in", nil)
}

// newCode returns six random digits.
func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (p *Portal) codeMAC(id, customerID, code string) string {
	m := hmac.New(sha256.New, p.codeKey)
	m.Write([]byte(p.d.ClinicID + "\x00" + customerID + "\x00" + id + "\x00" + code))
	return hex.EncodeToString(m.Sum(nil))
}

// requestCode sends a code when the address is a customer's, within the
// resend limits. Every outcome shows the same page.
func (p *Portal) requestCode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, formBytes)
	if err := r.ParseForm(); err != nil {
		render(w, http.StatusBadRequest, "signin", "Sign in", nil)
		return
	}
	ctx := r.Context()
	now := p.d.Clock()
	channel, address, ok := channelOf(r.PostFormValue("address"))
	if !ok {
		render(w, http.StatusOK, "signin", "Sign in", nil)
		return
	}
	view := verifyView{Address: address}
	if p.limited(address, now) {
		render(w, http.StatusOK, "verify", "Enter your code", view)
		return
	}
	cid, found, err := p.d.Directory.Find(ctx, p.d.ClinicID, channel, address)
	if err == nil && found {
		if active, aerr := p.d.Directory.Active(ctx, p.d.ClinicID, cid); aerr == nil && active {
			p.send(ctx, cid, channel, address, now)
		}
	} else {
		// The same work-free answer for an unknown address; count it so a
		// sweep of guesses runs into the limit.
		p.fail(address, now)
	}
	render(w, http.StatusOK, "verify", "Enter your code", view)
}

func (p *Portal) send(ctx context.Context, cid, channel, address string, now time.Time) {
	if n, err := p.d.Store.CodesSince(ctx, p.d.ClinicID, cid, now.Add(-ResendGap)); err != nil || n > 0 {
		return
	}
	if n, err := p.d.Store.CodesSince(ctx, p.d.ClinicID, cid, now.Add(-time.Hour)); err != nil || n >= CodesPerHour {
		p.audit(ctx, "customer.signin.limited", cid, "deny")
		return
	}
	id, err := ids.NewUUID()
	if err != nil {
		return
	}
	code, err := newCode()
	if err != nil {
		return
	}
	if err := p.d.Store.PutCode(ctx, Code{ID: id, TenantID: p.d.ClinicID, CustomerID: cid, HMAC: p.codeMAC(id, cid, code),
		CreatedAt: now.UTC(), ExpiresAt: now.Add(CodeLife).UTC(), Synthetic: true}); err != nil {
		return
	}
	text := "Your sign-in code is " + code + ". It works for 10 minutes. If you did not ask for it, you can ignore this message."
	if err := p.d.Sender.Send(ctx, p.d.ClinicID, channel, address, text); err != nil {
		p.audit(ctx, "customer.signin.sent", cid, "error")
		return
	}
	p.audit(ctx, "customer.signin.sent", cid, "allow")
}

const codeRefused = "That code did not work. Check it, or send a new one."

func (p *Portal) verify(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, formBytes)
	if err := r.ParseForm(); err != nil {
		render(w, http.StatusBadRequest, "signin", "Sign in", nil)
		return
	}
	ctx := r.Context()
	now := p.d.Clock()
	channel, address, ok := channelOf(r.PostFormValue("address"))
	code := strings.TrimSpace(r.PostFormValue("code"))
	view := verifyView{Address: address, Error: codeRefused}
	if !ok || !codeRE.MatchString(code) || p.limited(address, now) {
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	cid, found, err := p.d.Directory.Find(ctx, p.d.ClinicID, channel, address)
	if err != nil || !found {
		p.fail(address, now)
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	c, err := p.d.Store.LiveCode(ctx, p.d.ClinicID, cid, now)
	if err != nil {
		p.fail(address, now)
		p.audit(ctx, "customer.signin.fail", cid, "deny")
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	tries, err := p.d.Store.Attempt(ctx, p.d.ClinicID, c.ID)
	match := hmac.Equal([]byte(p.codeMAC(c.ID, cid, code)), []byte(c.HMAC))
	if err != nil || tries > CodeTries || !match {
		if err == nil && tries >= CodeTries {
			_ = p.d.Store.UseCode(ctx, p.d.ClinicID, c.ID, now)
		}
		p.fail(address, now)
		p.audit(ctx, "customer.signin.fail", cid, "deny")
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	if active, err := p.d.Directory.Active(ctx, p.d.ClinicID, cid); err != nil || !active {
		p.audit(ctx, "customer.signin.fail", cid, "deny")
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	if err := p.d.Store.UseCode(ctx, p.d.ClinicID, c.ID, now); err != nil {
		render(w, http.StatusUnauthorized, "verify", "Enter your code", view)
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		render(w, http.StatusInternalServerError, "verify", "Enter your code", view)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	sid, err := ids.NewUUID()
	if err != nil {
		render(w, http.StatusInternalServerError, "verify", "Enter your code", view)
		return
	}
	if err := p.d.Store.StartSession(ctx, Session{ID: sid, TenantID: p.d.ClinicID, CustomerID: cid, TokenSHA256: tokenHash(token),
		CreatedAt: now.UTC(), LastSeenAt: now.UTC(), Synthetic: true}); err != nil {
		render(w, http.StatusInternalServerError, "verify", "Enter your code", view)
		return
	}
	p.audit(ctx, "customer.signin.ok", cid, "allow")
	p.mu.Lock()
	delete(p.failures, address)
	p.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, Prefix, http.StatusSeeOther)
}

func (p *Portal) signout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" && len(c.Value) <= 128 {
		if s, err := p.d.Store.Session(r.Context(), p.d.ClinicID, tokenHash(c.Value)); err == nil {
			_ = p.d.Store.EndSession(r.Context(), p.d.ClinicID, s.ID, p.d.Clock())
			p.audit(r.Context(), "customer.signout", s.CustomerID, "allow")
		}
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
}
