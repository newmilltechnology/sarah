// Package visitweb is the guest's side of a video visits video visit on the
// web: the page a guest opens from their link, and the signaling that lets
// their browser and the host's app connect to each other directly.
//
// It is mounted by the server under Prefix on the portal's public listener,
// which sets the security headers and the rate limit. This package does not
// import the portal: the page frame comes in as a ShellFunc.
//
// Routes, all under Prefix:
//
//	GET  {tenant}.{secret}  the visit page (the link is not used up by loading it)
//	GET  (Prefix itself)    the same page, for a reload after joining
//	GET  static/visit.js    the page's script
//	POST join               uses up the link and sets the session cookie
//	GET  me                 the session's visit status, for a reload
//	GET  events             server-sent events: status changes and signals
//	POST signal             one signaling message to the host
//
// Signaling data (SDP and ICE candidates) is passed on and never read,
// logged or stored. Video and audio never touch the server.
package visitweb

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/videovisits"
	"newmill-platform/internal/modules/videovisits/visitsvc"
)

// Prefix is where the server mounts this package.
const Prefix = "/portal/visit/"

// ScriptPath is the page's script.
const ScriptPath = Prefix + "static/visit.js"

// CookieName is the session cookie, scoped to Prefix.
const CookieName = "nm_visit"

// RatePerMinutePerIP is the rate this section asks of the portal: ICE
// candidates come in bursts.
const RatePerMinutePerIP = 240

// statusPoll is how often an open event stream checks the visit's status.
const statusPoll = 2 * time.Second

// heartbeat keeps an idle event stream open through proxies.
const heartbeat = 15 * time.Second

//go:embed static/visit.js
var staticFS embed.FS

// ShellFunc draws the clinic-facing page frame. The server passes the
// portal's RenderShellStatus.
type ShellFunc func(w http.ResponseWriter, status int, title string, main template.HTML, scripts []string) error

// Joiner uses up a link. visitsvc.Service implements it.
type Joiner interface {
	Join(ctx context.Context, tenantID, secret string) (visitsvc.Joined, error)
}

// Visits reads a visit. visitsvc.Store implements it.
type Visits interface {
	GetVisit(ctx context.Context, tenantID, visitID string) (videovisits.Visit, bool, error)
}

// ICEServer is one STUN or TURN server handed to the browser.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// ICESource makes the STUN and TURN servers for one side of one visit, with
// credentials of their own. It is optional; without it the fixed list is
// used.
type ICESource func(visitID string, role videovisits.Role) []ICEServer

// Handler serves the guest's visit page and signaling.
type Handler struct {
	joiner   Joiner
	visits   Visits
	hub      *Hub
	shell    ShellFunc
	ice      []ICEServer
	source   ICESource
	clock    func() time.Time
	sessions *sessions
	script   []byte
	poll     time.Duration
	main     template.HTML
}

// New returns a Handler. ice may be empty; every other argument is required.
func New(j Joiner, v Visits, hub *Hub, shell ShellFunc, ice []ICEServer, clock func() time.Time) (*Handler, error) {
	if j == nil || v == nil || hub == nil || shell == nil || clock == nil {
		return nil, visitsvc.ErrMissingDependency
	}
	script, err := staticFS.ReadFile("static/visit.js")
	if err != nil {
		return nil, err
	}
	return &Handler{joiner: j, visits: v, hub: hub, shell: shell, ice: append([]ICEServer(nil), ice...),
		clock: clock, sessions: newSessions(), script: script, poll: statusPoll,
		main: pageFor(videovisits.NeutralWords)}, nil
}

// pageTmpl is the guest's page. data-host carries the word the page uses
// for the person the guest meets; visit.js reads it.
var pageTmpl = template.Must(template.New("visit").Parse(`<h1>Video visit</h1>
<p id="visit-status" role="status" data-host="{{.Host}}">Getting ready...</p>
<div class="visit-videos">
<video id="visit-remote" autoplay playsinline></video>
<video id="visit-local" autoplay playsinline muted></video>
</div>
<p><button id="visit-leave" type="button">Leave visit</button></p>`))

// pageFor renders the page with w, or with the neutral words when w is not
// valid.
func pageFor(w videovisits.Words) template.HTML {
	if !w.Valid() {
		w = videovisits.NeutralWords
	}
	var b strings.Builder
	if err := pageTmpl.Execute(&b, w); err != nil {
		return ""
	}
	return template.HTML(b.String()) // rendered by html/template above
}

// validLink reports whether s has the shape {tenant uuid}.{43-character secret}.
func validLink(s string) (tenantID, secret string, ok bool) {
	tenantID, secret, found := strings.Cut(s, ".")
	if !found || !ids.IsUUID(tenantID) || len(secret) != videovisits.TokenLen {
		return "", "", false
	}
	for _, r := range secret {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return "", "", false
		}
	}
	return tenantID, secret, true
}

func notFound(w http.ResponseWriter) { http.Error(w, "not found", http.StatusNotFound) }

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, Prefix)
	if !ok {
		notFound(w)
		return
	}
	switch {
	case rest == "static/visit.js" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(h.script)
	case rest == "join" && r.Method == http.MethodPost:
		h.join(w, r)
	case rest == "me" && r.Method == http.MethodGet:
		h.me(w, r)
	case rest == "events" && r.Method == http.MethodGet:
		h.events(w, r)
	case rest == "signal" && r.Method == http.MethodPost:
		h.signal(w, r)
	case r.Method == http.MethodGet && (rest == "" || isLink(rest)):
		_ = h.shell(w, http.StatusOK, "Video visit", h.main, []string{ScriptPath})
	case r.Method == http.MethodGet || r.Method == http.MethodPost:
		notFound(w)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func isLink(s string) bool { _, _, ok := validLink(s); return ok }

// sameOrigin refuses a cross-site POST: the body must be JSON, and an Origin
// header, when sent, must be this host.
func sameOrigin(r *http.Request) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type state struct {
	Role       videovisits.Role `json:"role"`
	Status     string           `json:"status"`
	ICEServers []ICEServer      `json:"iceServers"`
}

// SetICE has the handler make each visit's ICE servers with src. Call it
// before serving.
func (h *Handler) SetICE(src ICESource) { h.source = src }

// SetWords sets the words the guest's page uses, such as an industry layer's
// word for the host. Words that are not valid leave the neutral ones. Call it
// before the handler serves.
func (h *Handler) SetWords(w videovisits.Words) { h.main = pageFor(w) }

func (h *Handler) state(visitID string, role videovisits.Role, st videovisits.Status) state {
	return state{Role: role, Status: string(st), ICEServers: iceFor(h.ice, h.source, visitID, role)}
}

// iceFor is the visit's ICE servers: from src when there is one, else the
// fixed list; never nil.
func iceFor(fixed []ICEServer, src ICESource, visitID string, role videovisits.Role) []ICEServer {
	out := fixed
	if src != nil {
		out = src(visitID, role)
	}
	if out == nil {
		out = []ICEServer{}
	}
	return out
}

func (h *Handler) join(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	tenantID, secret, ok := validLink(body.Link)
	if !ok {
		http.Error(w, "link refused", http.StatusUnauthorized)
		return
	}
	j, err := h.joiner.Join(r.Context(), tenantID, secret)
	if err != nil || j.Role != videovisits.GuestRole {
		// A host's link is for the desktop app, never this page.
		http.Error(w, "link refused", http.StatusUnauthorized)
		return
	}
	now := h.clock()
	v, err := h.sessions.add(session{tenantID: tenantID, visitID: j.Visit.ID, role: j.Role, expires: now.Add(SessionTTL)}, now)
	if err != nil || v == "" {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: v, Path: Prefix, MaxAge: int(SessionTTL / time.Second),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, h.state(j.Visit.ID, j.Role, j.Visit.Status))
}

// current returns the request's session and its visit, or false.
func (h *Handler) current(r *http.Request) (session, videovisits.Visit, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return session{}, videovisits.Visit{}, false
	}
	sess, ok := h.sessions.get(c.Value, h.clock())
	if !ok {
		return session{}, videovisits.Visit{}, false
	}
	v, ok, err := h.visits.GetVisit(r.Context(), sess.tenantID, sess.visitID)
	if err != nil || !ok {
		return session{}, videovisits.Visit{}, false
	}
	return sess, v, true
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	sess, v, ok := h.current(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, h.state(v.ID, sess.role, v.Status))
}

func (h *Handler) signal(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sess, v, ok := h.current(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	var m Message
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxSignalBytes+256)).Decode(&m); err != nil || len(m.Data) > MaxSignalBytes {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// The guest asks for an offer and answers it; only the host offers.
	switch m.Type {
	case TypeReady, TypeAnswer, TypeICE, TypeBye:
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if v.Status != videovisits.InProgress {
		http.Error(w, "not admitted", http.StatusConflict)
		return
	}
	if err := h.hub.Send(sess.tenantID, sess.visitID, sess.role, m); err != nil {
		http.Error(w, "peer not connected", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	sess, v, ok := h.current(r)
	if !ok {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	stream(w, r, h.hub, h.visits, v, sess.role, h.poll)
}

// stream serves one side's server-sent events for visit v: its status when
// it changes, and the other side's signaling messages. It ends when the
// visit is over, the side reconnects elsewhere, or the request goes away.
func stream(w http.ResponseWriter, r *http.Request, hub *Hub, visits Visits, v videovisits.Visit, role videovisits.Role, every time.Duration) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// Subscribe before the first status, so a side that acts on it cannot
	// miss the reply.
	msgs, leave := hub.Subscribe(v.TenantID, v.ID, role)
	defer leave()
	status := v.Status
	if !send("status", map[string]string{"status": string(status)}) || status.Final() {
		return
	}
	poll := time.NewTicker(every)
	defer poll.Stop()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case m, open := <-msgs:
			if !open || !send("signal", m) {
				return
			}
		case <-beat.C:
			if _, err := io.WriteString(w, ": keep-alive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-poll.C:
			cur, ok, err := visits.GetVisit(r.Context(), v.TenantID, v.ID)
			if err != nil || !ok {
				return
			}
			if cur.Status != status {
				status = cur.Status
				if !send("status", map[string]string{"status": string(status)}) || status.Final() {
					return
				}
			}
		}
	}
}
