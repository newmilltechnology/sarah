// Package portalpages is the portal's own client-facing pages, each a
// portalweb.Section: the link pages (/portal/l/{link}, with
// /portal/intake/{link} kept as an alias for links already sent), which
// serve each link's registered purpose, intake among them, and booking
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
	"time"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalweb"
)

// IntakeRatePerMinutePerIP is the link pages' per-IP limit, and intake's.
const IntakeRatePerMinutePerIP = 30

// Intake is the intake purpose's pages: on an open, verified link, the
// clinic's form the link names, and its submission.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Intake struct {
	svc *portal.Service
}

// NewIntake returns the intake pages over svc.
func NewIntake(svc *portal.Service) *Intake { return &Intake{svc: svc} }

// Purpose is portal.intake with these pages as its Serve.
func (h *Intake) Purpose() portal.Purpose {
	return h.svc.IntakePurpose(h.Serve, portalweb.Policy{RatePerMinutePerIP: IntakeRatePerMinutePerIP})
}

// IntakeSections registers the intake purpose with purposes and returns
// the link pages over svc and purposes, to mount.
func IntakeSections(svc *portal.Service, purposes *portal.Purposes, clock func() time.Time) ([]portalweb.Section, error) {
	if err := purposes.Register(NewIntake(svc).Purpose()); err != nil {
		return nil, err
	}
	return NewLinks(svc, purposes, clock).Sections(), nil
}

// Serve is the intake purpose's Serve: the form on GET, its submission on
// POST (step "submit"; the form is already parsed and its CSRF checked).
func (h *Intake) Serve(w http.ResponseWriter, r *http.Request, o portal.Opened) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		f, err := h.svc.LinkForm(ctx, o.Link)
		if err != nil {
			internal(w)
			return
		}
		renderForm(w, http.StatusOK, o.CSRF, f, nil, nil)
	case http.MethodPost:
		if r.PostForm.Get("step") != "submit" {
			badRequest(w)
			return
		}
		h.postSubmit(ctx, w, r, o)
	default:
		portalweb.NotFound(w)
	}
}

func (h *Intake) postSubmit(ctx context.Context, w http.ResponseWriter, r *http.Request, o portal.Opened) {
	f, err := h.svc.LinkForm(ctx, o.Link)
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
		problems := map[string]string{}
		if ae, ok := err.(*portal.AnswerError); ok {
			problems[ae.Key] = problemText(ae.Problem)
		}
		renderForm(w, http.StatusUnprocessableEntity, o.CSRF, f, answers, problems)
		return
	}
	if _, err := h.svc.SubmitOn(ctx, o.Link, answers, o.Complete); err != nil {
		if err == portal.ErrLinkRefused {
			cantUse(w)
			return
		}
		renderForm(w, http.StatusUnprocessableEntity, o.CSRF, f, answers, map[string]string{"": "We couldn't save your answers. Check them and try again."})
		return
	}
	render(w, http.StatusOK, "Thank you", "thanks", nil)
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

func renderForm(w http.ResponseWriter, status int, csrf string, f portal.Form, answers portal.Answers, problems map[string]string) {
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
