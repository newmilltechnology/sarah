// Package portalpages is the portal's own client-facing pages, each a
// portalweb.Section: the link pages (/portal/l/{link}), which serve each
// link's registered purpose, and booking (/portal/book/{clinic}). Every
// page answers 404 when the clinic has the portal off. Intake moved to the
// forms module (plan v2): a clinic sends an intake form as a forms.sign
// link.
//
// Nothing here logs. A link's token is in its URL; the pages send
// Referrer-Policy no-referrer and never write the URL, a token, a date or an
// answer anywhere but the response.
package portalpages

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"html/template"
	"net/http"

	"newmill-platform/internal/modules/portal/portalweb"
)

// RatePerMinutePerIP is the link pages' per-IP limit.
const RatePerMinutePerIP = 30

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

func renderBirth(w http.ResponseWriter, status int, csrf string, failed bool) {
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
