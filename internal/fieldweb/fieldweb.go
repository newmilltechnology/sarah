// Package fieldweb signs field workers (the property build's maintenance
// techs and vendors) in on the portal listener, from a phone, and serves
// the modules' field pages and the upload path behind that sign-in (Nicky,
// 2026-11-20: the property test is one tech on a phone).
//
// Only the property roles may sign in here: clinic staff and admins use the
// window. Sign-in is email, password and the authenticator code, always: no
// switch lowers it on this listener, and there is no security key (a key is
// bound to the window's origin). The session is the core's (same idle and
// absolute limits), held in a __Host- cookie that is HttpOnly, Secure and
// SameSite=Strict; every unsafe request must also come from this origin.
package fieldweb

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/uploads"
	"newmill-platform/internal/uploads/uploadhttp"
)

// Prefix is everything this package serves.
const Prefix = "/portal/field/"

// CookieName holds the field session token.
const CookieName = "__Host-bedstone_field"

// Lockout: this many failed sign-ins for one email within the window locks
// that email out for the rest of the window.
const (
	maxFailures   = 5
	failureWindow = 15 * time.Minute
	formBytes     = 4096
)

// Handler is a field page or action; a is the signed-in field worker.
type Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// Deps are what the field pages need.
type Deps struct {
	Users    users.Store
	Sessions *session.Manager
	Audit    *audit.Writer
	FieldKey []byte           // opens the TOTP secret
	Files    *uploads.Service // nil: no uploads from the phone
	ClinicID string           // the one clinic this portal serves
	Clock    func() time.Time
}

// Field is the field workers' part of the portal.
type Field struct {
	d     Deps
	mux   *http.ServeMux
	dummy string
	home  string // where a signed-in worker lands; set by SetHome

	mu       sync.Mutex
	failures map[string][]time.Time
}

var modulePatternRE = regexp.MustCompile(`^(GET|POST) /portal/field/([a-z][a-z0-9-]*)/[^ ]*$`)

// reserved are the first path segments this package serves itself.
var reserved = map[string]bool{"signin": true, "signout": true, "uploads": true, "static": true}

// New returns a Field.
func New(d Deps) (*Field, error) {
	if d.Users == nil || d.Sessions == nil || d.Audit == nil || len(d.FieldKey) != 32 || !ids.IsUUID(d.ClinicID) {
		return nil, errors.New("fieldweb: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	dummy, err := password.Hash("SYNTH-dummy-" + d.ClinicID)
	if err != nil {
		return nil, errors.New("fieldweb: dummy hash")
	}
	f := &Field{d: d, mux: http.NewServeMux(), dummy: dummy, failures: map[string][]time.Time{}}
	f.mux.HandleFunc("GET "+Prefix+"signin", f.signinPage)
	f.mux.HandleFunc("POST "+Prefix+"signin", f.signin)
	f.mux.HandleFunc("POST "+Prefix+"signout", f.signout)
	f.mux.HandleFunc("GET "+Prefix+"{$}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		home := f.home
		f.mu.Unlock()
		if _, ok := f.actor(r); !ok || home == "" {
			http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, home, http.StatusSeeOther)
	})
	if d.Files != nil {
		for _, rt := range uploadhttp.Routes(d.Files, Prefix+"uploads") {
			f.mux.Handle(rt.Pattern, f.require(Handler(rt.Handler), false))
		}
	}
	return f, nil
}

// SetHome names the page a signed-in worker lands on (a GET path a module
// added with Handle, such as "/portal/field/property/jobs").
func (f *Field) SetHome(path string) error {
	if !modulePatternRE.MatchString("GET "+path) || strings.ContainsAny(path, "{}") {
		return errors.New("fieldweb: home not allowed")
	}
	f.mu.Lock()
	f.home = path
	f.mu.Unlock()
	return nil
}

// Handle adds a module's page or action under /portal/field/<module>/.
// Only a signed-in field worker reaches h.
func (f *Field) Handle(pattern string, h Handler) error {
	m := modulePatternRE.FindStringSubmatch(pattern)
	if m == nil || reserved[m[2]] || h == nil {
		return errors.New("fieldweb: pattern not allowed")
	}
	f.mux.Handle(pattern, f.require(h, true))
	return nil
}

// Section is what the portal server mounts. Pages may load same-origin
// scripts (the upload script); inline script is never allowed.
func (f *Field) Section() portalweb.Section {
	return portalweb.Section{Prefix: Prefix, Handler: f, Policy: portalweb.Policy{ScriptSelf: true, ConnectSelf: true, Geolocation: true}}
}

// ServeHTTP checks the origin of unsafe requests, then routes.
func (f *Field) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	f.mux.ServeHTTP(w, r)
}

// sameOrigin requires an Origin header naming this host (CSRF guard on top
// of the SameSite=Strict cookie).
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Scheme == "https" && u.Host == r.Host
}

// require turns a Handler into an http.Handler that needs a field session.
// page decides what a missing session gets: a redirect to sign in, or 401.
func (f *Field) require(h Handler, page bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := f.actor(r)
		if !ok {
			if page && r.Method == http.MethodGet {
				http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
				return
			}
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		h(w, r, a)
	})
}

func (f *Field) actor(r *http.Request) (authz.Actor, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return authz.Actor{}, false
	}
	sess, err := f.d.Sessions.Check(r.Context(), c.Value)
	if err != nil || sess.MFAVerifiedAt == nil || sess.TenantID != f.d.ClinicID {
		return authz.Actor{}, false
	}
	u, err := f.d.Users.Get(r.Context(), sess.TenantID, sess.UserID)
	if err != nil || u.DisabledAt != nil || !authz.PropertyRole(u.Role) {
		return authz.Actor{}, false
	}
	return authz.Actor{TenantID: sess.TenantID, UserID: u.ID, Role: u.Role, MFAVerified: true}, true
}

func (f *Field) audit(ctx context.Context, action, actor, outcome string) error {
	return f.d.Audit.Record(ctx, audit.Event{TenantID: f.d.ClinicID, ActorUserID: actor, Action: action,
		ObjectType: "session", Outcome: outcome, Source: "portal", At: f.d.Clock().UTC()})
}

// locked reports whether key has too many recent failures; it drops old ones.
func (f *Field) locked(key string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	keep := f.failures[key][:0]
	for _, t := range f.failures[key] {
		if now.Sub(t) < failureWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(f.failures, key)
		return false
	}
	f.failures[key] = keep
	return len(keep) >= maxFailures
}

func (f *Field) fail(key string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[key] = append(f.failures[key], now)
}

var signinTmpl = template.Must(template.New("signin").Parse(`<h1>Sign in</h1>
{{if .}}<p class="error">{{.}}</p>{{end}}
<form method="post" action="/portal/field/signin" autocomplete="on">
<label>Email <input type="email" name="email" autocomplete="username" required></label>
<label>Password <input type="password" name="password" autocomplete="current-password" required></label>
<label>Authenticator code <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" autocomplete="one-time-code" required></label>
<button type="submit">Sign in</button>
</form>`))

func (f *Field) showSignin(w http.ResponseWriter, status int, msg string) {
	var b strings.Builder
	_ = signinTmpl.Execute(&b, msg)
	_ = portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: "Sign in", Main: template.HTML(b.String())})
}

func (f *Field) signinPage(w http.ResponseWriter, r *http.Request) {
	f.showSignin(w, http.StatusOK, "")
}

const signinRefused = "That did not work. Check your email, password and code, and try again."

// signin checks email, password and code in one step. Every refusal looks
// the same and costs the same password check.
func (f *Field) signin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, formBytes)
	if err := r.ParseForm(); err != nil {
		f.showSignin(w, http.StatusBadRequest, signinRefused)
		return
	}
	ctx := r.Context()
	now := f.d.Clock()
	email := users.NormalizeEmail(r.PostFormValue("email"))
	key := strings.ToLower(email)
	if f.locked(key, now) {
		_ = f.audit(ctx, "field.signin.limited", "", "deny")
		f.showSignin(w, http.StatusTooManyRequests, signinRefused)
		return
	}
	u, err := f.d.Users.FindByEmail(ctx, f.d.ClinicID, email)
	hash, actor := f.dummy, ""
	if err == nil {
		hash, actor = u.PasswordHash, u.ID
	}
	ok, _ := password.Verify(r.PostFormValue("password"), hash)
	valid := err == nil && ok && u.DisabledAt == nil && authz.PropertyRole(u.Role) && u.MFAEnabled && len(u.TOTPSecretEnc) > 0
	if valid {
		valid = f.codeOK(ctx, u, r.PostFormValue("code"), now)
	}
	if !valid {
		f.fail(key, now)
		_ = f.audit(ctx, "field.signin.fail", actor, "deny")
		f.showSignin(w, http.StatusUnauthorized, signinRefused)
		return
	}
	token, err := f.d.Sessions.Start(ctx, u.TenantID, u.ID)
	if err != nil {
		f.showSignin(w, http.StatusInternalServerError, signinRefused)
		return
	}
	if err := f.d.Sessions.VerifyMFA(ctx, token); err != nil {
		_ = f.d.Sessions.Logout(ctx, token)
		f.showSignin(w, http.StatusInternalServerError, signinRefused)
		return
	}
	if err := f.audit(ctx, "field.signin.ok", u.ID, "allow"); err != nil {
		_ = f.d.Sessions.Logout(ctx, token)
		f.showSignin(w, http.StatusInternalServerError, signinRefused)
		return
	}
	f.mu.Lock()
	delete(f.failures, key)
	f.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, Prefix, http.StatusSeeOther)
}

// codeOK checks the authenticator code, once only per time step.
func (f *Field) codeOK(ctx context.Context, u users.User, code string, now time.Time) bool {
	secret, err := fieldcrypt.Open(f.d.FieldKey, u.TOTPSecretEnc, fieldcrypt.TOTPSecretAAD(u.TenantID, u.ID))
	if err != nil {
		return false
	}
	step, err := totp.Validate(secret, code, now, 6, totp.SHA1)
	for i := range secret {
		secret[i] = 0
	}
	if err != nil {
		return false
	}
	advanced, err := f.d.Users.AdvanceTOTPStep(ctx, u.TenantID, u.ID, step)
	return err == nil && advanced
}

func (f *Field) signout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		if a, ok := f.actor(r); ok {
			_ = f.audit(r.Context(), "field.signout", a.UserID, "allow")
		}
		_ = f.d.Sessions.Logout(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	http.Redirect(w, r, Prefix+"signin", http.StatusSeeOther)
}
