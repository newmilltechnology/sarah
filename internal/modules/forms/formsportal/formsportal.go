// Package formsportal is the signing page of the portal link purpose
// forms.sign: on an open, verified portal link, a person sees the form the
// link names, fills it in if it is still a draft, ticks the consent and
// signs with their typed name. Drawn signatures need a script the portal
// page does not carry yet, so a business that takes drawn signatures only
// gets a page that says so.
//
// This package never imports the portal module. The build's wiring turns
// the portal's Opened into an Opened here and hands over the portal's page
// shell. Nothing here logs; answers and names reach only the response.
package formsportal

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"net/http"

	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
)

// Label is the purpose's name as staff see it.
const Label = "Sign a form"

// RatePerMinutePerIP is the signing page's own per-IP limit, on top of the
// portal link pages' limit.
const RatePerMinutePerIP = 30

// Opened is an open, verified portal link as the signing page gets it.
type Opened struct {
	Link formsvc.Link
	// CSRF is the request's double-submit token; the form posts it as "csrf".
	CSRF string
	// Complete is the portal's: write in its transaction, link used, commit.
	Complete formsvc.Complete
}

// Shell draws main in the portal's page shell with status and title.
type Shell func(w http.ResponseWriter, status int, title string, main template.HTML) error

// Signer is the forms service as the page uses it.
type Signer interface {
	LinkForm(ctx context.Context, l formsvc.Link) (formsvc.LinkView, error)
	SignOnLink(ctx context.Context, l formsvc.Link, in formsvc.LinkSignInput, complete formsvc.Complete) (forms.Signature, error)
}

// Pages is the signing page.
type Pages struct {
	svc      Signer
	shell    Shell
	notFound func(http.ResponseWriter)
}

// New returns the signing page over svc, drawn in shell; notFound answers a
// method the page does not take.
func New(svc Signer, shell Shell, notFound func(http.ResponseWriter)) (*Pages, error) {
	if svc == nil || shell == nil || notFound == nil {
		return nil, errors.New("formsportal: service, shell and not-found page are required")
	}
	return &Pages{svc: svc, shell: shell, notFound: notFound}, nil
}

//go:embed templates/*.html
var files embed.FS

var pages = template.Must(template.ParseFS(files, "templates/*.html"))

// Serve is the purpose's Serve: the form on GET, the signing on POST (step
// "sign"; the portal has already parsed the form and checked its CSRF).
func (p *Pages) Serve(w http.ResponseWriter, r *http.Request, o Opened) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		v, err := p.svc.LinkForm(ctx, o.Link)
		if err != nil {
			p.failed(w, err)
			return
		}
		p.form(w, http.StatusOK, o.CSRF, v, nil, "", nil)
	case http.MethodPost:
		if r.PostForm.Get("step") != "sign" {
			p.render(w, http.StatusBadRequest, "Something went wrong", "problem", nil)
			return
		}
		p.sign(ctx, w, r, o)
	default:
		p.notFound(w)
	}
}

func (p *Pages) sign(ctx context.Context, w http.ResponseWriter, r *http.Request, o Opened) {
	v, err := p.svc.LinkForm(ctx, o.Link)
	if err != nil {
		p.failed(w, err)
		return
	}
	answers := forms.Answers{}
	if v.Fill {
		for _, f := range v.Version.Definition.Fields {
			if f.Kind == forms.KindInfo {
				continue
			}
			if a := r.PostForm.Get("f_" + f.Key); a != "" {
				answers[f.Key] = a
			}
		}
	}
	name := r.PostForm.Get("typed_name")
	consent := r.PostForm.Get("consent") == "yes"
	switch {
	case !v.Typed:
		p.form(w, http.StatusUnprocessableEntity, o.CSRF, v, answers, "", nil)
		return
	case !consent:
		p.form(w, http.StatusUnprocessableEntity, o.CSRF, v, answers, "Tick the box to agree before you sign.", nil)
		return
	}
	if v.Fill {
		if _, err := v.Version.Definition.Validate(answers); err != nil {
			var ae *forms.AnswerError
			problems := map[string]string{}
			if errors.As(err, &ae) {
				problems[ae.Key] = problemText(ae.Problem)
			}
			p.form(w, http.StatusUnprocessableEntity, o.CSRF, v, answers, "Some answers need another look.", problems)
			return
		}
	}
	if _, err := forms.CheckMark(forms.Mark{Kind: forms.MarkTyped, TypedName: name}); err != nil {
		p.form(w, http.StatusUnprocessableEntity, o.CSRF, v, answers, "Type your full name to sign.", nil)
		return
	}
	_, err = p.svc.SignOnLink(ctx, o.Link, formsvc.LinkSignInput{Answers: answers,
		Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: name}, Consent: consent}, o.Complete)
	var ap *formsvc.AnswerProblem
	switch {
	case err == nil:
		p.render(w, http.StatusOK, "Thank you", "thanks", nil)
	case errors.As(err, &ap):
		p.form(w, http.StatusUnprocessableEntity, o.CSRF, v, answers, "Some answers need another look.",
			map[string]string{ap.Key: problemText(ap.Problem)})
	case errors.Is(err, formsvc.ErrLinkClosed), errors.Is(err, forms.ErrMissing), errors.Is(err, forms.ErrBadRequest):
		p.render(w, http.StatusNotFound, "Link not available", "cantuse", nil)
	default:
		p.render(w, http.StatusInternalServerError, "Something went wrong", "problem", nil)
	}
}

// failed answers a link whose form cannot be shown: a response that can no
// longer be signed looks like any other link that cannot be used.
func (p *Pages) failed(w http.ResponseWriter, err error) {
	if errors.Is(err, forms.ErrInternal) {
		p.render(w, http.StatusInternalServerError, "Something went wrong", "problem", nil)
		return
	}
	p.render(w, http.StatusNotFound, "Link not available", "cantuse", nil)
}

func problemText(problem string) string {
	switch problem {
	case forms.ProblemRequired:
		return "Please answer this question."
	case forms.ProblemTooLong:
		return "This answer is too long."
	case forms.ProblemBadDate:
		return "Enter a date as year-month-day."
	case forms.ProblemBadChoice, forms.ProblemBadYesNo:
		return "Pick one of the choices."
	default:
		return "Check this answer."
	}
}

// fieldView is one item as the page draws it.
type fieldView struct {
	Label    string
	Name     string
	Value    string
	Problem  string
	Text     string
	Options  []string
	Required bool
	Info     bool
	Long     bool
	Date     bool
	Choice   bool
	YesNo    bool
	Max      int
}

type formView struct {
	CSRF      string
	Title     string
	Fill      bool
	Typed     bool
	Fields    []fieldView
	Statement string
	Consent   string
	Problem   string
}

func (p *Pages) form(w http.ResponseWriter, status int, csrf string, v formsvc.LinkView, answers forms.Answers, problem string, problems map[string]string) {
	if answers == nil || !v.Fill {
		answers = v.Answers
	}
	fv := formView{CSRF: csrf, Title: v.Version.TemplateName, Fill: v.Fill, Typed: v.Typed,
		Statement: v.Version.Definition.Statement, Consent: v.ConsentText, Problem: problem}
	for _, f := range v.Version.Definition.Fields {
		x := fieldView{Label: f.Label, Name: "f_" + f.Key, Value: answers[f.Key], Problem: problems[f.Key], Text: f.Text,
			Options: f.Options, Required: f.Required, Max: forms.MaxTextRunes}
		switch f.Kind {
		case forms.KindInfo:
			x.Info = true
		case forms.KindLongText:
			x.Long, x.Max = true, forms.MaxLongTextRunes
		case forms.KindDate:
			x.Date = true
		case forms.KindChoice:
			x.Choice = true
		case forms.KindYesNo:
			x.YesNo = true
		}
		fv.Fields = append(fv.Fields, x)
	}
	title := fv.Title
	if title == "" {
		title = "Sign a form"
	}
	p.render(w, status, title, "sign", fv)
}

// render draws the named content template in the portal's shell.
func (p *Pages) render(w http.ResponseWriter, status int, title, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	_ = p.shell(w, status, title, template.HTML(buf.String()))
}
