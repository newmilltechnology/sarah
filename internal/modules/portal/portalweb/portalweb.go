// Package portalweb is the public web layer every module's public pages
// mount on: the portal's own form and booking pages, and other modules'
// pages such as a video visit page. It runs on the portal's own listener,
// apart from the staff API, so that only it ever faces the internet.
//
// A module mounts a Section, a handler under a prefix of /portal/, with a
// Policy. The Server wraps every section with the security headers its
// policy calls for (a strict Content-Security-Policy with no inline script,
// a Permissions-Policy, no caching, no referrer) and a per-IP rate limit.
// RenderShell draws the plain public page frame with the stylesheet served
// from /portal/static/. Nothing here carries New Mill branding: pages the
// business's own customers see carry nothing of New Mill.
//
// Standard library only: net/http and html/template, no JavaScript
// framework, no outside fonts, scripts or images.
package portalweb

import (
	"bytes"
	"embed"
	"errors"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Prefixes.
const (
	// Root is the path every section lives under.
	Root = "/portal/"
	// StaticPrefix serves the shell's stylesheet; no section may use it.
	StaticPrefix = "/portal/static/"
	// VisitPrefix is reserved for the video visit page another module
	// mounts. The portal mounts nothing there itself.
	VisitPrefix = "/portal/visit/"
)

// DefaultRatePerMinutePerIP is the per-IP limit of a section whose Policy
// leaves RatePerMinutePerIP at zero.
const DefaultRatePerMinutePerIP = 60

// Policy is what a section's pages may do in the browser, and how often one
// address may ask for them.
type Policy struct {
	// ScriptSelf allows same-origin external scripts (script-src 'self').
	// Inline script is never allowed.
	ScriptSelf bool
	// ConnectSelf allows same-origin fetch and websocket (connect-src
	// 'self').
	ConnectSelf bool
	// Camera and Microphone allow the page itself to ask for them.
	Camera     bool
	Microphone bool
	// Geolocation lets the page ask for the device's location (the field
	// pages stamp a job update with where it was made; Nicky's property scope).
	Geolocation bool
	// RatePerMinutePerIP is how many requests one address may make to the
	// section a minute; zero is DefaultRatePerMinutePerIP.
	RatePerMinutePerIP int
}

// CSP returns the Content-Security-Policy of p.
func (p Policy) CSP() string {
	parts := []string{"default-src 'none'", "style-src 'self'", "img-src 'self'"}
	if p.ScriptSelf {
		parts = append(parts, "script-src 'self'")
	}
	if p.ConnectSelf {
		parts = append(parts, "connect-src 'self'")
	}
	parts = append(parts, "form-action 'self'", "frame-ancestors 'none'", "base-uri 'none'")
	return strings.Join(parts, "; ")
}

// PermissionsPolicy returns the Permissions-Policy of p.
func (p Policy) PermissionsPolicy() string {
	camera, mic := "camera=()", "microphone=()"
	if p.Camera {
		camera = "camera=(self)"
	}
	if p.Microphone {
		mic = "microphone=(self)"
	}
	geo := "geolocation=()"
	if p.Geolocation {
		geo = "geolocation=(self)"
	}
	return camera + ", " + mic + ", " + geo
}

func (p Policy) rate() int {
	if p.RatePerMinutePerIP <= 0 {
		return DefaultRatePerMinutePerIP
	}
	return p.RatePerMinutePerIP
}

// SetHeaders sets the security headers of p on h.
func SetHeaders(h http.Header, p Policy) {
	h.Set("Content-Security-Policy", p.CSP())
	h.Set("Permissions-Policy", p.PermissionsPolicy())
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// Section is a module's pages under one prefix.
type Section struct {
	// Prefix is a path under /portal/ ending in a slash, such as
	// "/portal/book/". The section gets every path under it.
	Prefix  string
	Handler http.Handler
	Policy  Policy
}

// Errors of Mount.
var (
	ErrBadPrefix = errors.New("portalweb: a section prefix must be a clean path under /portal/ ending in a slash")
	ErrOverlap   = errors.New("portalweb: section prefix overlaps another")
	ErrNoHandler = errors.New("portalweb: a section needs a handler")
)

type mounted struct {
	Section
	limit *Limiter
}

// Server serves the mounted sections and the shell's static files. Any path
// no section holds is a plain 404. It is safe for concurrent use.
type Server struct {
	clock  func() time.Time
	static http.Handler
	sLimit *Limiter

	mu       sync.RWMutex
	sections []mounted
}

// NewServer returns a Server with no sections. clock nil is time.Now.
func NewServer(clock func() time.Time) *Server {
	if clock == nil {
		clock = time.Now
	}
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic("portalweb: embedded static files missing")
	}
	return &Server{
		clock:  clock,
		static: http.StripPrefix(StaticPrefix, http.FileServer(http.FS(sub))),
		sLimit: NewLimiter(DefaultRatePerMinutePerIP*4, clock),
	}
}

// validPrefix reports a clean path under /portal/, ending in a slash, of
// lower-case letters, digits, '-' and '_' segments.
func validPrefix(p string) bool {
	if !strings.HasPrefix(p, Root) || !strings.HasSuffix(p, "/") || len(p) <= len(Root) || len(p) > 128 {
		return false
	}
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return false
			}
		}
	}
	return true
}

// Mount adds a section. A prefix that is not a clean path under /portal/
// ending in a slash, that is or holds /portal/static/, or that overlaps a
// mounted section's (one a prefix of the other) is refused.
func (s *Server) Mount(sec Section) error {
	if sec.Handler == nil {
		return ErrNoHandler
	}
	if !validPrefix(sec.Prefix) || overlaps(sec.Prefix, StaticPrefix) {
		return ErrBadPrefix
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.sections {
		if overlaps(m.Prefix, sec.Prefix) {
			return ErrOverlap
		}
	}
	s.sections = append(s.sections, mounted{Section: sec, limit: NewLimiter(sec.Policy.rate(), s.clock)})
	return nil
}

func overlaps(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, StaticPrefix) {
		SetHeaders(w.Header(), Policy{})
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.sLimit.Allow(ClientIP(r)) {
			TooMany(w)
			return
		}
		// Cached stylesheets are fine; pages are never cached.
		w.Header().Set("Cache-Control", "public, max-age=3600")
		s.static.ServeHTTP(w, r)
		return
	}
	s.mu.RLock()
	var hit *mounted
	for i := range s.sections {
		if strings.HasPrefix(path, s.sections[i].Prefix) {
			hit = &s.sections[i]
			break
		}
	}
	s.mu.RUnlock()
	if hit == nil {
		SetHeaders(w.Header(), Policy{})
		NotFound(w)
		return
	}
	SetHeaders(w.Header(), hit.Policy)
	if !hit.limit.Allow(ClientIP(r)) {
		TooMany(w)
		return
	}
	hit.Handler.ServeHTTP(w, r)
}

// ClientIP is the address of the connection, never a forwarded header: no
// proxy is trusted yet.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Limiter counts requests per key in fixed one-minute windows. Keys are
// kept for the current window only. It is safe for concurrent use.
type Limiter struct {
	perMinute int
	clock     func() time.Time

	mu     sync.Mutex
	window int64
	counts map[string]int
}

// maxLimiterKeys bounds a Limiter's memory within one window; past it every
// new key is refused until the window turns.
const maxLimiterKeys = 100000

// NewLimiter returns a Limiter allowing perMinute requests a minute per key.
func NewLimiter(perMinute int, clock func() time.Time) *Limiter {
	if clock == nil {
		clock = time.Now
	}
	return &Limiter{perMinute: perMinute, clock: clock, counts: map[string]int{}}
}

// Allow counts one request for key and reports whether it is within the
// limit.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.clock().Unix() / 60
	if w != l.window {
		l.window = w
		l.counts = map[string]int{}
	}
	n, ok := l.counts[key]
	if !ok && len(l.counts) >= maxLimiterKeys {
		return false
	}
	if n >= l.perMinute {
		return false
	}
	l.counts[key] = n + 1
	return true
}

//go:embed static templates
var staticFS embed.FS

var shellTmpl = template.Must(template.ParseFS(staticFS, "templates/shell.html"))

// ShellPage is one page in the shell.
type ShellPage struct {
	Title string
	// Main is the page's own content, already safe HTML.
	Main template.HTML
	// Scripts are same-origin script paths, each its own external script
	// element. Nothing is ever inline.
	Scripts []string
}

// ErrBadScript is returned for a script that is not a same-origin path.
var ErrBadScript = errors.New("portalweb: a script must be a same-origin path")

// RenderShell writes page in the shell with status 200.
func RenderShell(w http.ResponseWriter, page ShellPage) error {
	return RenderShellStatus(w, http.StatusOK, page)
}

// RenderShellStatus writes page in the shell with status.
func RenderShellStatus(w http.ResponseWriter, status int, page ShellPage) error {
	for _, s := range page.Scripts {
		if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\:") {
			return ErrBadScript
		}
	}
	var buf bytes.Buffer
	if err := shellTmpl.Execute(&buf, page); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// NotFound writes the plain not-found page.
func NotFound(w http.ResponseWriter) {
	_ = RenderShellStatus(w, http.StatusNotFound, ShellPage{Title: "Not found",
		Main: "<h1>Not found</h1><p>This page isn't available. If you were sent a link, ask whoever sent it for a new one.</p>"})
}

// TooMany writes the plain too-many-requests page.
func TooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	_ = RenderShellStatus(w, http.StatusTooManyRequests, ShellPage{Title: "Please wait",
		Main: "<h1>Please wait</h1><p>Too many tries in a short time. Wait a minute, then try again.</p>"})
}
