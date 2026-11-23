package portalpages

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
)

// The link pages' prefixes. A link's page is LinkPrefix + its LinkRef;
// IntakePrefix is the same pages under the path intake links were sent with
// before purposes, kept so those links still open.
const (
	LinkPrefix = "/portal/l/"
	// IntakePrefix is an alias of LinkPrefix.
	// Clinical layer (plan v2): intake, moves there; wording left as is.
	IntakePrefix = "/portal/intake/"
)

// Cookie names and limits.
const (
	csrfCookie     = "portal_csrf"
	sessionCookie  = "portal_session"
	sessionMaxAge  = 30 * time.Minute
	maxSessions    = 10000
	maxBodyBytes   = 512 << 10
	linkPostsLimit = 10
)

// linkSession is a person who has passed a link's verifier (given the
// right date of birth). It lives in memory only, for one link, until the
// link is completed or the session ends.
type linkSession struct {
	tenantID string
	linkID   string
	expires  time.Time
}

// Links serves every link page: it parses the link, looks it up, checks
// its state and portal.enabled, runs its verifier (the date-of-birth step,
// its session cookie, CSRF, the per-link limit and the lock after wrong
// tries), then hands the request to the link's purpose's Serve with the
// purpose's Policy headers. Every way a link fails shows the same page.
type Links struct {
	svc       *portal.Service
	purposes  *portal.Purposes
	clock     func() time.Time
	linkLimit *portalweb.Limiter

	mu       sync.Mutex
	sessions map[string]linkSession

	limMu      sync.Mutex
	purposeLim map[string]*portalweb.Limiter
}

// NewLinks returns the link pages over svc and purposes. clock nil is
// time.Now.
func NewLinks(svc *portal.Service, purposes *portal.Purposes, clock func() time.Time) *Links {
	if clock == nil {
		clock = time.Now
	}
	return &Links{svc: svc, purposes: purposes, clock: clock, linkLimit: portalweb.NewLimiter(linkPostsLimit, clock),
		sessions: map[string]linkSession{}, purposeLim: map[string]*portalweb.Limiter{}}
}

// Sections returns the link pages under LinkPrefix and IntakePrefix, each
// limited per IP as intake always was.
func (h *Links) Sections() []portalweb.Section {
	policy := portalweb.Policy{RatePerMinutePerIP: IntakeRatePerMinutePerIP}
	return []portalweb.Section{
		{Prefix: LinkPrefix, Handler: h, Policy: policy},
		{Prefix: IntakePrefix, Handler: h, Policy: policy},
	}
}

// prefixOf is the link prefix path is under.
func prefixOf(path string) string {
	if strings.HasPrefix(path, IntakePrefix) {
		return IntakePrefix
	}
	return LinkPrefix
}

// ServeHTTP implements http.Handler.
func (h *Links) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix := prefixOf(r.URL.Path)
	ref := strings.TrimPrefix(r.URL.Path, prefix)
	tenantID, token, ok := portal.ParseLinkRef(ref)
	if !ok || !h.svc.Enabled(r.Context(), tenantID) {
		portalweb.NotFound(w)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.get(w, r, tenantID, token, prefix)
	case http.MethodPost:
		h.post(w, r, tenantID, token, ref, prefix)
	default:
		w.Header().Set("Allow", "GET, POST")
		portalweb.NotFound(w)
	}
}

// openLink checks the link and finds its purpose; false when the page has
// been answered.
func (h *Links) openLink(ctx context.Context, w http.ResponseWriter, tenantID, token string) (portal.Link, portal.Purpose, bool) {
	l, err := h.svc.Check(ctx, tenantID, token)
	if err != nil {
		cantUse(w)
		return portal.Link{}, portal.Purpose{}, false
	}
	p, ok := h.purposes.Lookup(l.Purpose)
	if !ok {
		h.svc.NoteUnknownPurpose(ctx, l)
		cantUse(w)
		return portal.Link{}, portal.Purpose{}, false
	}
	return l, p, true
}

func (h *Links) get(w http.ResponseWriter, r *http.Request, tenantID, token, prefix string) {
	ctx := r.Context()
	l, p, ok := h.openLink(ctx, w, tenantID, token)
	if !ok {
		return
	}
	csrf := ensureCSRF(w, r)
	sid := ""
	if h.svc.NeedsBirthDate(ctx, l) {
		if sid, ok = h.session(r, tenantID, l.ID); !ok {
			renderBirth(w, http.StatusOK, csrf, false)
			return
		}
	}
	h.serve(w, r, p, l, sid, csrf, prefix)
}

func (h *Links) post(w http.ResponseWriter, r *http.Request, tenantID, token, ref, prefix string) {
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
	if r.PostForm.Get("step") == "birth" {
		h.postBirth(ctx, w, r, tenantID, token, csrf, prefix)
		return
	}
	l, p, ok := h.openLink(ctx, w, tenantID, token)
	if !ok {
		return
	}
	sid := ""
	switch {
	case h.svc.NeedsBirthDate(ctx, l):
		if sid, ok = h.session(r, tenantID, l.ID); !ok {
			renderBirth(w, http.StatusOK, csrf, false)
			return
		}
	case l.Verify == portal.VerifyBirthDate:
		// The clinic has the date-of-birth check off: the link passes, and
		// the chain says so, as every submission has always recorded.
		if err := h.svc.NoteCheckOff(ctx, l); err != nil {
			internal(w)
			return
		}
	}
	h.serve(w, r, p, l, sid, csrf, prefix)
}

// postBirth runs the date-of-birth verifier and, when it passes, starts a
// session for the link and sends the browser back to the link's page.
// Every failure looks the same, the date-of-birth page again: a wrong date,
// a locked, used or expired link, or one whose purpose has no such step.
func (h *Links) postBirth(ctx context.Context, w http.ResponseWriter, r *http.Request, tenantID, token, csrf, prefix string) {
	date, err := time.Parse(portal.DateLayout, strings.TrimSpace(r.PostForm.Get("birth_date")))
	if err != nil {
		date = time.Time{}
	}
	l, err := h.svc.Check(ctx, tenantID, token)
	if err == nil {
		if _, known := h.purposes.Lookup(l.Purpose); !known {
			h.svc.NoteUnknownPurpose(ctx, l)
			err = portal.ErrLinkRefused
		}
	}
	if err == nil {
		_, err = h.svc.VerifyBirthDate(ctx, l, date)
	}
	if err != nil {
		renderBirth(w, http.StatusOK, csrf, true)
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
	h.sessions[id] = linkSession{tenantID: l.TenantID, linkID: l.ID, expires: now.Add(sessionMaxAge)}
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: prefix, MaxAge: int(sessionMaxAge / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
}

// serve hands an open, verified link to its purpose, with the purpose's
// headers and, when it sets one, its own per-IP rate.
func (h *Links) serve(w http.ResponseWriter, r *http.Request, p portal.Purpose, l portal.Link, sid, csrf, prefix string) {
	l.TokenHash = nil
	o := portal.Opened{Link: l, Session: sid, CSRF: csrf,
		Complete: func(ctx context.Context, write func(tx pgx.Tx) error) error {
			err := h.svc.Complete(ctx, l, write)
			if err == nil && sid != "" {
				h.mu.Lock()
				delete(h.sessions, sid)
				h.mu.Unlock()
				http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: prefix, MaxAge: -1,
					Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			}
			return err
		}}
	portalweb.SetHeaders(w.Header(), p.Policy)
	if p.Policy.RatePerMinutePerIP > 0 && !h.purposeLimiter(p).Allow(portalweb.ClientIP(r)) {
		portalweb.TooMany(w)
		return
	}
	p.Serve(w, r, o)
}

// purposeLimiter is the per-IP limiter of purpose p.
func (h *Links) purposeLimiter(p portal.Purpose) *portalweb.Limiter {
	h.limMu.Lock()
	defer h.limMu.Unlock()
	lim, ok := h.purposeLim[p.Key]
	if !ok {
		lim = portalweb.NewLimiter(p.Policy.RatePerMinutePerIP, h.clock)
		h.purposeLim[p.Key] = lim
	}
	return lim
}

// session returns the id of the live session in the request for the link.
func (h *Links) session(r *http.Request, tenantID, linkID string) (string, bool) {
	id := sessionID(r)
	if id == "" {
		return "", false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok || s.tenantID != tenantID || s.linkID != linkID || !h.clock().Before(s.expires) {
		return "", false
	}
	return id, true
}

// prune drops ended sessions. h.mu is held.
func (h *Links) prune(now time.Time) {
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
