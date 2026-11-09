package main

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"sync"

	"newmill-platform/assets"
	"newmill-platform/client/coreclient"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

type authenticator interface {
	Login(ctx context.Context, tenantID, email, password string) (bool, error)
	VerifyMFA(ctx context.Context, code string) error
	Me(ctx context.Context) (coreclient.Me, error)
	Logout(ctx context.Context) error
}

var _ authenticator = (*coreclient.Client)(nil)

type authPhase int

const (
	phaseSignedOut authPhase = iota
	phaseWaitingCode
	phaseSignedIn
)

type signedHandler struct {
	recs       []clientfixtures.Record
	auth       authenticator
	page       *pageHandler
	schedule   *scheduleHandler
	patient    *patientHandler
	signinTmpl *template.Template
	codeTmpl   *template.Template

	mu    sync.Mutex
	phase authPhase
	me    coreclient.Me
}

const signinTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Bedstone - sign in</title>
<link rel="stylesheet" href="/ui/workshop.css">
</head>
<body class="signin-page">
<form class="signin" method="post" action="/signin">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  <p class="hint">Sign in to your clinic. Synthetic data only.</p>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  <label for="clinic">Clinic</label>
  <input id="clinic" name="clinic" autocomplete="off" value="{{.Clinic}}">
  <label for="email">Email</label>
  <input id="email" name="email" type="email" autocomplete="username" value="{{.Email}}">
  <label for="password">Password</label>
  <input id="password" name="password" type="password" autocomplete="current-password">
  <button type="submit">Sign in</button>
</form>
</body>
</html>
`

const codeTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Bedstone - sign in</title>
<link rel="stylesheet" href="/ui/workshop.css">
</head>
<body class="signin-page">
<form class="signin" method="post" action="/signin/code">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  <p class="hint">Enter the 6-digit code from your authenticator app.</p>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  <label for="code">Code</label>
  <input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6">
  <button type="submit">Continue</button>
</form>
<form class="signout" method="post" action="/signout"><button type="submit">Cancel</button></form>
</body>
</html>
`

type signinData struct {
	Clinic string
	Email  string
	Error  string
}

type codeData struct {
	Error string
}

func newSignedHandler(recs []clientfixtures.Record, auth authenticator) http.Handler {
	active, discharged, archived := statusCounts(recs)
	return &signedHandler{
		recs: recs,
		auth: auth,
		page: &pageHandler{
			recs:       recs,
			tmpl:       template.Must(template.New("page").Parse(sidebarTemplate + pageTemplate)),
			schedule:   newScheduleHandler(recs),
			patient:    newPatientHandler(recs),
			active:     active,
			discharged: discharged,
			archived:   archived,
		},
		schedule:   newScheduleHandler(recs),
		patient:    newPatientHandler(recs),
		signinTmpl: template.Must(template.New("signin").Parse(signinTemplate)),
		codeTmpl:   template.Must(template.New("code").Parse(codeTemplate)),
	}
}

func securityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", securityPolicy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func redirect(w http.ResponseWriter, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusSeeOther)
}

func writePlain(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}

func (h *signedHandler) snapshot() (authPhase, coreclient.Me) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.phase, h.me
}

func (h *signedHandler) setWaitingCode() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.phase = phaseWaitingCode
	h.me = coreclient.Me{}
}

func (h *signedHandler) setSignedIn(me coreclient.Me) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.phase = phaseSignedIn
	h.me = me
}

func (h *signedHandler) setSignedOut() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.phase = phaseSignedOut
	h.me = coreclient.Me{}
}

func (h *signedHandler) renderSignin(w http.ResponseWriter, r *http.Request, clinic, email, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf strings.Builder
	if err := h.signinTmpl.Execute(&buf, signinData{Clinic: clinic, Email: email, Error: message}); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(buf.String()))
	}
}

func (h *signedHandler) renderCode(w http.ResponseWriter, r *http.Request, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf strings.Builder
	if err := h.codeTmpl.Execute(&buf, codeData{Error: message}); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(buf.String()))
	}
}

func (h *signedHandler) serveAsset(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (h *signedHandler) serveSignedPages(w http.ResponseWriter, r *http.Request, displayName string) {
	switch r.URL.Path {
	case "/":
		h.page.render(w, r, displayName)
	case "/schedule":
		h.schedule.render(w, r, displayName)
	default:
		if strings.HasPrefix(r.URL.Path, "/clients/") {
			h.patient.render(w, r, displayName)
			return
		}
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

func (h *signedHandler) serveGet(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/ui/workshop.css":
		h.serveAsset(w, r, "text/css; charset=utf-8", workshopCSS)
		return
	case "/brand/lockup.svg":
		h.serveAsset(w, r, "image/svg+xml", assets.LockupColorSVG)
		return
	case "/brand/lockup-reverse.svg":
		h.serveAsset(w, r, "image/svg+xml", assets.LockupReverseSVG)
		return
	case "/signin":
		h.renderSignin(w, r, "", "", "")
		return
	case "/signin/code":
		phase, _ := h.snapshot()
		if phase != phaseWaitingCode {
			redirect(w, "/signin")
			return
		}
		h.renderCode(w, r, "")
		return
	}

	phase, me := h.snapshot()
	if phase != phaseSignedIn {
		redirect(w, "/signin")
		return
	}
	h.serveSignedPages(w, r, me.DisplayName)
}

func (h *signedHandler) login(w http.ResponseWriter, r *http.Request) {
	clinic := strings.TrimSpace(r.FormValue("clinic"))
	email := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")

	if clinic == "" || email == "" || password == "" {
		h.renderSignin(w, r, clinic, email, "Fill in all three fields.")
		return
	}

	mfaRequired, err := h.auth.Login(r.Context(), clinic, email, password)
	if err != nil {
		var apiErr *coreclient.APIError
		if errors.As(err, &apiErr) {
			h.renderSignin(w, r, clinic, email, "Sign-in failed. Check the details and try again.")
		} else {
			h.renderSignin(w, r, clinic, email, "Cannot reach the server.")
		}
		return
	}

	if mfaRequired {
		h.setWaitingCode()
		redirect(w, "/signin/code")
		return
	}

	me, err := h.auth.Me(r.Context())
	if err != nil {
		var apiErr *coreclient.APIError
		if errors.As(err, &apiErr) {
			h.renderSignin(w, r, clinic, email, "Sign-in failed. Check the details and try again.")
		} else {
			h.renderSignin(w, r, clinic, email, "Cannot reach the server.")
		}
		return
	}

	h.setSignedIn(me)
	redirect(w, "/")
}

func (h *signedHandler) verifyCode(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.FormValue("code"))
	if code == "" {
		h.renderCode(w, r, "Fill in the code.")
		return
	}

	if err := h.auth.VerifyMFA(r.Context(), code); err != nil {
		var apiErr *coreclient.APIError
		if errors.As(err, &apiErr) {
			h.renderCode(w, r, "That code did not work. Try the current one.")
		} else {
			h.renderCode(w, r, "Cannot reach the server.")
		}
		return
	}

	me, err := h.auth.Me(r.Context())
	if err != nil {
		var apiErr *coreclient.APIError
		if errors.As(err, &apiErr) {
			h.renderCode(w, r, "That code did not work. Try the current one.")
		} else {
			h.renderCode(w, r, "Cannot reach the server.")
		}
		return
	}

	h.setSignedIn(me)
	redirect(w, "/")
}

func (h *signedHandler) logout(w http.ResponseWriter, r *http.Request) {
	_ = h.auth.Logout(r.Context())
	h.setSignedOut()
	redirect(w, "/signin")
}

func (h *signedHandler) servePost(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/signin", "/signin/code", "/signout":
	default:
		writePlain(w, http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}

	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		writePlain(w, http.StatusForbidden, "forbidden\n")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writePlain(w, http.StatusRequestEntityTooLarge, "request too large\n")
		} else {
			writePlain(w, http.StatusBadRequest, "bad request\n")
		}
		return
	}

	switch r.URL.Path {
	case "/signin":
		h.login(w, r)
	case "/signin/code":
		h.verifyCode(w, r)
	case "/signout":
		h.logout(w, r)
	}
}

func (h *signedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.serveGet(w, r)
	case http.MethodPost:
		h.servePost(w, r)
	default:
		writePlain(w, http.StatusMethodNotAllowed, "method not allowed\n")
	}
}
