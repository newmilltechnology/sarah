// Package portalpages is the portal's own client-facing pages, each a
// portalweb.Section: intake (/portal/intake/{link}) and booking
// (/portal/book/{clinic}). Every page answers 404 when the clinic has the
// portal off.
//
// Nothing here logs. A link's token is in its URL; the pages send
// Referrer-Policy no-referrer and never write the URL, a token, a date or an
// answer anywhere but the response.
package portalpages

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"html/template"
	"net/http"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
)

// IntakePrefix is where the intake pages live.
// Clinical layer (plan v2): intake, moves there; wording left as is.
const IntakePrefix = "/portal/intake/"

// Cookie names and lifetimes.
const (
	csrfCookie     = "portal_csrf"
	sessionCookie  = "portal_session"
	sessionMaxAge  = 30 * time.Minute
	maxSessions    = 10000
	maxBodyBytes   = 512 << 10
	linkPostsLimit = 10
)

// IntakeRatePerMinutePerIP is the intake section's per-IP limit.
const IntakeRatePerMinutePerIP = 30

// intakeSession is a client who has given the right date of birth for one
// link. The date stays in memory only, until the form is sent or the
// session ends, because Submit checks it again.
type intakeSession struct {
	tenantID string
	linkID   string
	birth    time.Time
	expires  time.Time
}

// Intake serves the intake pages.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Intake struct {
	svc       *portal.Service
	clock     func() time.Time
	linkLimit *portalweb.Limiter

	mu       sync.Mutex
	sessions map[string]intakeSession
}

// NewIntake returns the intake pages over svc. clock nil is time.Now.
func NewIntake(svc *portal.Service, clock func() time.Time) *Intake {
	if clock == nil {
		clock = time.Now
	}
	return &Intake{svc: svc, clock: clock, linkLimit: portalweb.NewLimiter(linkPostsLimit, clock),
		sessions: map[string]intakeSession{}}
}

// IntakeSection returns the intake pages as a section to mount.
func IntakeSection(svc *portal.Service, clock func() time.Time) portalweb.Section {
	return portalweb.Section{Prefix: IntakePrefix, Handler: NewIntake(svc, clock),
		Policy: portalweb.Policy{RatePerMinutePerIP: IntakeRatePerMinutePerIP}}
}

// ServeHTTP implements http.Handler.
func (h *Intake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimPrefix(r.URL.Path, IntakePrefix)
	tenantID, token, ok := portal.ParseLinkRef(ref)
	if !ok || !h.svc.Enabled(r.Context(), tenantID) {
		portalweb.NotFound(w)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.get(w, r, tenantID, token)
	case http.MethodPost:
		h.post(w, r, tenantID, token, ref)
	default:
		w.Header().Set("Allow", "GET, POST")
		portalweb.NotFound(w)
	}
}

func (h *Intake) get(w http.ResponseWriter, r *http.Request, tenantID, token string) {
	ctx := r.Context()
	l, err := h.svc.Check(ctx, tenantID, token)
	if err != nil {
		cantUse(w)
		return
	}
	csrf := ensureCSRF(w, r)
	if h.svc.BirthDateCheckOn(ctx, tenantID) {
		if _, ok := h.session(r, tenantID, l.ID); !ok {
			h.renderBirth(w, http.StatusOK, csrf, false)
			return
		}
	}
	f, err := h.svc.LinkForm(ctx, l)
	if err != nil {
		internal(w)
		return
	}
	h.renderForm(w, http.StatusOK, csrf, f, nil, nil)
}

func (h *Intake) post(w http.ResponseWriter, r *http.Request, tenantID, token, ref string) {
	ctx := r.Context()
	if !h.linkLimit.Allow(refKey(ref)) {
		portalweb.TooMany(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		badRequest(w)
		return
	}
	csrf, ok := checkCSRF(r)
	if !ok {
		forbidden(w)
		return
	}
	switch r.PostForm.Get("step") {
	case "birth":
		h.postBirth(ctx, w, r, tenantID, token, csrf)
	case "submit":
		h.postSubmit(ctx, w, r, tenantID, token, csrf)
	default:
		badRequest(w)
	}
}

func (h *Intake) postBirth(ctx context.Context, w http.ResponseWriter, r *http.Request, tenantID, token, csrf string) {
	date, err := time.Parse(portal.DateLayout, strings.TrimSpace(r.PostForm.Get("birth_date")))
	if err != nil {
		date = time.Time{}
	}
	l, err := h.svc.CheckBirthDate(ctx, tenantID, token, date)
	if err != nil {
		// Every failure looks the same: wrong date, locked, used, expired.
		h.renderBirth(w, http.StatusOK, csrf, true)
		return
	}
	id, err := randomText()
	if err != nil {
		internal(w)
		return
	}
	now := h.clock()
	h.mu.Lock()
	h.prune(now)
	if len(h.sessions) >= maxSessions {
		h.mu.Unlock()
		portalweb.TooMany(w)
		return
	}
	h.sessions[id] = intakeSession{tenantID: tenantID, linkID: l.ID, birth: date, expires: now.Add(sessionMaxAge)}
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: IntakePrefix, MaxAge: int(sessionMaxAge / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
}

func (h *Intake) postSubmit(ctx context.Context, w http.ResponseWriter, r *http.Request, tenantID, token, csrf string) {
	l, err := h.svc.Check(ctx, tenantID, token)
	if err != nil {
		cantUse(w)
		return
	}
	var birth time.Time
	sid := ""
	if h.svc.BirthDateCheckOn(ctx, tenantID) {
		s, ok := h.session(r, tenantID, l.ID)
		if !ok {
			h.renderBirth(w, http.StatusOK, csrf, false)
			return
		}
		birth, sid = s.birth, sessionID(r)
	}
	f, err := h.svc.LinkForm(ctx, l)
	if err != nil {
		internal(w)
		return
	}
	answers := portal.Answers{}
	for _, fd := range f.Fields {
		if v := r.PostForm.Get("f_" + fd.Key); v != "" {
			answers[fd.Key] = v
		}
	}
	if _, err := f.Validate(answers); err != nil {
		var problem *portal.AnswerError
		problems := map[string]string{}
		if ae, ok := err.(*portal.AnswerError); ok {
			problem = ae
			problems[problem.Key] = problemText(problem.Problem)
		}
		h.renderForm(w, http.StatusUnprocessableEntity, csrf, f, answers, problems)
		return
	}
	if _, err := h.svc.Submit(ctx, tenantID, token, birth, answers); err != nil {
		if err == portal.ErrLinkRefused {
			cantUse(w)
			return
		}
		h.renderForm(w, http.StatusUnprocessableEntity, csrf, f, answers, map[string]string{"": "We couldn't save your answers. Check them and try again."})
		return
	}
	if sid != "" {
		h.mu.Lock()
		delete(h.sessions, sid)
		h.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: IntakePrefix, MaxAge: -1,
			Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	}
	render(w, http.StatusOK, "Thank you", "thanks", nil)
}

// session returns the live session in the request for the link.
func (h *Intake) session(r *http.Request, tenantID, linkID string) (intakeSession, bool) {
	id := sessionID(r)
	if id == "" {
		return intakeSession{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok || s.tenantID != tenantID || s.linkID != linkID || !h.clock().Before(s.expires) {
		return intakeSession{}, false
	}
	return s, true
}

// prune drops ended sessions. h.mu is held.
func (h *Intake) prune(now time.Time) {
	for id, s := range h.sessions {
		if !now.Before(s.expires) {
			delete(h.sessions, id)
		}
	}
}

func sessionID(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil || len(c.Value) != 43 {
		return ""
	}
	return c.Value
}

// refKey is the per-link limit's key: a hash of the link reference, so the
// token itself is never a map key.
func refKey(ref string) string {
	sum := sha256.Sum256([]byte(ref))
	return hex.EncodeToString(sum[:])
}

func randomText() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ensureCSRF returns the request's CSRF cookie value, or sets a new one. The
// form carries the same value (double submit); the cookie is SameSite
// Strict, so another site's form cannot send it.
func ensureCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) == 43 {
		if _, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil {
			return c.Value
		}
	}
	v, err := randomText()
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: v, Path: portalweb.Root,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	return v
}

// checkCSRF reports whether the posted token matches the cookie.
func checkCSRF(r *http.Request) (string, bool) {
	c, err := r.Cookie(csrfCookie)
	if err != nil || len(c.Value) != 43 {
		return "", false
	}
	got := r.PostForm.Get("csrf")
	if subtle.ConstantTimeCompare([]byte(got), []byte(c.Value)) != 1 {
		return "", false
	}
	return c.Value, true
}

func problemText(p string) string {
	switch p {
	case portal.ProblemRequired:
		return "Please answer this question."
	case portal.ProblemTooLong:
		return "This answer is too long."
	case portal.ProblemBadDate:
		return "Enter a date as year-month-day."
	case portal.ProblemBadChoice, portal.ProblemBadYesNo:
		return "Pick one of the choices."
	default:
		return "Check this answer."
	}
}

// fieldView is one question as the form page draws it.
type fieldView struct {
	portal.FormField
	Name    string
	Value   string
	Problem string
	Long    bool
	Date    bool
	Choice  bool
	YesNo   bool
	Max     int
}

type formView struct {
	CSRF    string
	Title   string
	Fields  []fieldView
	Problem string
}

func (h *Intake) renderForm(w http.ResponseWriter, status int, csrf string, f portal.Form, answers portal.Answers, problems map[string]string) {
	v := formView{CSRF: csrf, Title: f.Name, Problem: problems[""]}
	for _, fd := range f.Fields {
		fv := fieldView{FormField: fd, Name: "f_" + fd.Key, Value: answers[fd.Key], Problem: problems[fd.Key], Max: portal.MaxTextRunes}
		switch fd.Kind {
		case portal.KindLongText:
			fv.Long, fv.Max = true, portal.MaxLongTextRunes
		case portal.KindDate:
			fv.Date = true
		case portal.KindChoice:
			fv.Choice = true
		case portal.KindYesNo:
			fv.YesNo = true
		}
		v.Fields = append(v.Fields, fv)
	}
	if len(problems) > 0 && v.Problem == "" {
		v.Problem = "Some answers need another look."
	}
	render(w, status, f.Name, "form", v)
}

func (h *Intake) renderBirth(w http.ResponseWriter, status int, csrf string, failed bool) {
	render(w, status, "Confirm it's you", "birth", struct {
		CSRF   string
		Failed bool
	}{csrf, failed})
}

func cantUse(w http.ResponseWriter) {
	render(w, http.StatusNotFound, "Link not available", "cantuse", nil)
}

func badRequest(w http.ResponseWriter) {
	render(w, http.StatusBadRequest, "Something went wrong", "problem", nil)
}

func forbidden(w http.ResponseWriter) {
	render(w, http.StatusForbidden, "Page expired", "expired", nil)
}

func internal(w http.ResponseWriter) {
	render(w, http.StatusInternalServerError, "Something went wrong", "problem", nil)
}

// render draws the named content template in the shell.
func render(w http.ResponseWriter, status int, title, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	_ = portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: template.HTML(buf.String())})
}
