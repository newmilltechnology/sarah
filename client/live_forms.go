//go:build !assembly || m_forms

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The Forms pages: templates and their draft editor, a customer's forms,
// filling one in, signing it with a typed name, checking a signature, the
// signed PDF, voiding, and links for the customer to sign through the
// portal. They ask the server's forms routes, which answer 404 when the
// server does not carry the forms module; the pages then say forms are
// off. The server decides who may do what; the pages hide only what a role
// cannot use. Answers and names are shown and kept nowhere: not in the
// address, a cookie or a file. Nothing here says a signature meets any law.

// formsAPI is what the Forms pages ask of the server.
// *coreclient.Client implements it; tests use a fake.
type formsAPI interface {
	FormTemplates(ctx context.Context) ([]coreclient.FormTemplate, error)
	CreateFormTemplate(ctx context.Context, name string) (string, error)
	FormTemplate(ctx context.Context, id string) (coreclient.FormTemplate, []coreclient.FormVersion, error)
	SaveFormDraft(ctx context.Context, id string, d coreclient.FormDefinition) error
	PublishFormTemplate(ctx context.Context, id string) (coreclient.FormVersion, error)
	RetireFormTemplate(ctx context.Context, id string) error
	FormResponses(ctx context.Context, ownerType, ownerID string) ([]coreclient.FormResponse, error)
	StartFormResponse(ctx context.Context, versionID, ownerType, ownerID, amends string) (string, error)
	FormResponse(ctx context.Context, id string) (coreclient.FormFull, error)
	SaveFormAnswers(ctx context.Context, id string, answers map[string]string) error
	SubmitFormResponse(ctx context.Context, id string) error
	FormSignTerms(ctx context.Context) (coreclient.FormSignTerms, error)
	SignFormResponse(ctx context.Context, id, signerKind, typedName string, consent bool) (coreclient.FormSignature, error)
	VerifyFormResponse(ctx context.Context, id string) (coreclient.FormCheck, error)
	MakeFormPDF(ctx context.Context, id string) (coreclient.FormSignature, error)
	VoidFormResponse(ctx context.Context, id, reason string) error
	MakeSignLink(ctx context.Context, customerID, responseID string, days int) (coreclient.SignLink, error)
	SignLinks(ctx context.Context, customerID string) ([]coreclient.SignLinkStatus, error)
	RevokePortalLink(ctx context.Context, linkID string) error
}

var _ formsAPI = (*coreclient.Client)(nil)

// formsOwnerType is the owner of every response the window starts: a
// customer of the neutral customers module.
const formsOwnerType = "customer"

// formsOff is the pages' text when the server does not carry forms.
const formsOff = "Forms are off on this server."

// Notices chosen by a code in the address, never by text from it.
var formsNotices = map[string]string{
	"created":      "Template made. Add its items, then publish it.",
	"saved":        "Draft saved. Publish it when it is ready.",
	"published":    "Published. New forms use this version; forms already started keep theirs.",
	"retired":      "Retired. No new forms can start from it; the ones already made stay.",
	"answers":      "Saved.",
	"submitted":    "Submitted. The answers are final.",
	"signed":       "Signed. The signature, the time and the document hash are recorded.",
	"pdf":          "The signed PDF is stored with the customer's documents.",
	"verified":     "The record matches what was signed.",
	"mismatch":     "The record does not match what was signed. Tell the administrator.",
	"pdf_mismatch": "The answers match what was signed, but the stored PDF does not. Tell the administrator.",
	"voided":       "Voided. It stays on the record, marked void.",
	"revoked":      "The link is closed. It will not open again.",
	"failed":       "The server could not do that.",
}

// Limits the pages check before asking the server, which checks them again.
const (
	formsMaxName      = 200
	formsMaxFields    = 100
	formsMaxTypedName = 200
	formsMaxKey       = 50
	formsBlankRows    = 3
)

// Field kinds, signature modes and void reasons, as the server names them.
var (
	formsKinds = []formsOpt{{"text", "Short answer"}, {"longtext", "Long answer"}, {"date", "Date"},
		{"choice", "Pick one"}, {"yesno", "Yes or no"}, {"info", "Text to read (no answer)"}}
	formsClasses = []formsOpt{{"1", "Everyday details"}, {"2", "Sensitive: hidden from the front desk"},
		{"3", "Most restricted"}}
	formsVoidReasons = []formsOpt{{"entered_in_error", "Entered in error"}, {"wrong_owner", "On the wrong customer"},
		{"withdrawn", "Withdrawn"}}
)

type formsOpt struct{ Value, Label string }

func (h *liveHandler) formsAPI() (formsAPI, bool) {
	f, ok := h.api.(formsAPI)
	return f, ok
}

// formsRoutes serves everything under /forms.
func (h *liveHandler) formsRoutes(w http.ResponseWriter, r *http.Request) {
	f, ok := h.formsAPI()
	if !ok {
		_, me := h.state()
		h.render(w, r, "message", pageView{Title: "Forms", Me: me, Nav: "forms", Error: formsOff})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/forms")
	post := r.Method == http.MethodPost
	q := r.URL.Query()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	notice, errMsg := formsNotices[q.Get("notice")], formsNotices[q.Get("error")]
	switch {
	case path == "" && !post:
		h.formsHome(w, r, f, q.Get("customer"), notice, errMsg, "")
	case path == "/templates" && post:
		h.formsCreateTemplate(w, r, f)
	case path == "/responses" && post:
		h.formsStart(w, r, f)
	case len(parts) == 2 && parts[0] == "templates" && parts[1] != "" && !post:
		h.formsTemplatePage(w, r, f, parts[1], notice, errMsg, nil)
	case len(parts) == 3 && parts[0] == "templates" && parts[1] != "" && post:
		switch parts[2] {
		case "draft":
			h.formsSaveDraft(w, r, f, parts[1])
		case "publish", "retire":
			h.formsTemplateStep(w, r, f, parts[1], parts[2])
		default:
			writePlain(w, http.StatusNotFound, "not found\n")
		}
	case len(parts) == 2 && parts[0] == "responses" && parts[1] != "" && !post:
		h.formsResponsePage(w, r, f, parts[1], formsResponseState{Made: h.takeMadeLink(q.Get("made"), parts[1]),
			Notice: notice, Error: errMsg})
	case len(parts) == 3 && parts[0] == "responses" && parts[1] != "" && post:
		h.formsResponseAction(w, r, f, parts[1], parts[2])
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// formsOffErr reports whether err means the server does not carry forms.
func formsOffErr(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

func (h *liveHandler) formsIsAdmin() bool {
	_, me := h.state()
	return me.Role == "admin"
}

// ---- Home: templates and a customer's forms ----

type formsRespRow struct {
	coreclient.FormResponse
	Pill string
}

type formsHomeView struct {
	Off       bool
	Admin     bool
	Templates []coreclient.FormTemplate
	Active    []coreclient.FormTemplate
	Customers []coreclient.ClientSummary
	// CustomerID and Customer are the customer picked, if any.
	CustomerID string
	Customer   string
	Responses  []formsRespRow
	NewName    string
}

// formsPill is the existing pill colour for a response's status.
func formsPill(status string) string {
	switch status {
	case "signed":
		return "confirmed"
	case "voided":
		return "archived"
	default:
		return "active"
	}
}

func (h *liveHandler) formsHome(w http.ResponseWriter, r *http.Request, f formsAPI, customerID, notice, errMsg, newName string) {
	ctx := r.Context()
	_, me := h.state()
	v := formsHomeView{Admin: me.Role == "admin", NewName: newName}
	page := pageView{Title: "Forms", Me: me, Nav: "forms", Notice: notice, Error: errMsg, Data: &v}
	list, err := f.FormTemplates(ctx)
	if err != nil {
		if formsOffErr(err) {
			v.Off = true
			h.render(w, r, "forms", page)
			return
		}
		h.fail(w, r, err)
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	v.Templates = list
	for _, t := range list {
		if t.Status == "active" {
			v.Active = append(v.Active, t)
		}
	}
	customers, names := h.customerNames(ctx)
	v.Customers = customers
	if customerID = strings.TrimSpace(customerID); customerID != "" {
		v.CustomerID, v.Customer = customerID, msgName(names, customerID, "Customer")
		rs, err := f.FormResponses(ctx, formsOwnerType, customerID)
		if err != nil {
			if h.signedOutOn(err) {
				h.fail(w, r, err)
				return
			}
			page.Error = friendly(err)
		}
		for _, x := range rs {
			v.Responses = append(v.Responses, formsRespRow{FormResponse: x, Pill: formsPill(x.Status)})
		}
	}
	h.render(w, r, "forms", page)
}

func (h *liveHandler) formsCreateTemplate(w http.ResponseWriter, r *http.Request, f formsAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	raw := r.FormValue("name")
	name, ok := checkText(raw, formsMaxName)
	if !ok {
		h.formsHome(w, r, f, "", "", "Give the template a name of up to 200 characters.", raw)
		return
	}
	id, err := f.CreateFormTemplate(r.Context(), name)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.formsHome(w, r, f, "", "", friendly(err), raw)
		return
	}
	redirect(w, "/forms/templates/"+url.PathEscape(id)+"?notice=created")
}

// formsStart starts a form for a customer from the latest version of a
// template, or a corrected copy of one when amends is set.
func (h *liveHandler) formsStart(w http.ResponseWriter, r *http.Request, f formsAPI) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	customerID := strings.TrimSpace(r.FormValue("customer_id"))
	templateID := strings.TrimSpace(r.FormValue("template_id"))
	if customerID == "" || templateID == "" {
		h.formsHome(w, r, f, customerID, "", "Pick a customer and a form.", "")
		return
	}
	id, msg, err := h.formsStartFrom(r.Context(), f, templateID, customerID, "")
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.formsHome(w, r, f, customerID, "", msg, "")
		return
	}
	redirect(w, "/forms/responses/"+url.PathEscape(id))
}

// errNoVersion stands for a template with nothing published.
var errNoVersion = errors.New("forms: no published version")

// formsStartFrom starts a response from templateID's latest version and
// returns its id, or the page's text for the error.
func (h *liveHandler) formsStartFrom(ctx context.Context, f formsAPI, templateID, customerID, amends string) (string, string, error) {
	_, versions, err := f.FormTemplate(ctx, templateID)
	if err != nil {
		return "", friendly(err), err
	}
	if len(versions) == 0 {
		return "", "This form has no published version yet.", errNoVersion
	}
	latest := versions[0]
	for _, x := range versions[1:] {
		if x.Version > latest.Version {
			latest = x
		}
	}
	id, err := f.StartFormResponse(ctx, latest.ID, formsOwnerType, customerID, amends)
	if err != nil {
		return "", friendly(err), err
	}
	return id, "", nil
}

// ---- A template and its draft editor ----

// draftRow is one item in the editor. Key is set for an item that came
// from the saved draft; a new item's key is made from its label.
type draftRow struct {
	I        int
	Order    int
	Key      string
	Label    string
	Kind     string
	Required bool
	Class    string
	Options  string
	Text     string
}

type formsTemplateView struct {
	T         coreclient.FormTemplate
	Versions  []coreclient.FormVersion
	Admin     bool
	Rows      []draftRow
	N         int
	Signature string
	Statement string
	// FromVersion is set when the editor starts from the latest version
	// because the template has no draft.
	FromVersion int
	Kinds       []formsOpt
	Classes     []formsOpt
}

// formsTemplatePage shows a template; posted, when set, are the editor's
// rows as typed, kept after a refused save.
func (h *liveHandler) formsTemplatePage(w http.ResponseWriter, r *http.Request, f formsAPI, id, notice, errMsg string, posted *formsTemplateView) {
	ctx := r.Context()
	_, me := h.state()
	t, versions, err := f.FormTemplate(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		msg := friendly(err)
		if formsOffErr(err) {
			msg = "Not found, or forms are off on this server."
		}
		h.render(w, r, "message", pageView{Title: "Forms", Me: me, Nav: "forms", Error: msg})
		return
	}
	sort.SliceStable(versions, func(i, j int) bool { return versions[i].Version > versions[j].Version })
	v := formsTemplateView{T: t, Versions: versions, Admin: me.Role == "admin", Kinds: formsKinds, Classes: formsClasses,
		Signature: "none"}
	switch {
	case posted != nil:
		v.Rows, v.Signature, v.Statement = posted.Rows, posted.Signature, posted.Statement
	case t.Draft != nil:
		v.Rows, v.Signature, v.Statement = rowsOf(*t.Draft), t.Draft.Signature, t.Draft.Statement
	case len(versions) > 0:
		d := versions[0].Definition
		v.Rows, v.Signature, v.Statement, v.FromVersion = rowsOf(d), d.Signature, d.Statement, versions[0].Version
	}
	for i := 0; i < formsBlankRows; i++ {
		v.Rows = append(v.Rows, draftRow{Kind: "text", Class: "1"})
	}
	for i := range v.Rows {
		v.Rows[i].I = i
		if v.Rows[i].Order == 0 {
			v.Rows[i].Order = i + 1
		}
	}
	v.N = len(v.Rows)
	h.render(w, r, "forms_template", pageView{Title: "Forms", Me: me, Nav: "forms", Notice: notice, Error: errMsg, Data: &v})
}

func rowsOf(d coreclient.FormDefinition) []draftRow {
	out := make([]draftRow, 0, len(d.Fields))
	for i, x := range d.Fields {
		c := strconv.Itoa(x.Class)
		if x.Class < 1 || x.Class > 3 {
			c = "1"
		}
		out = append(out, draftRow{Order: i + 1, Key: x.Key, Label: x.Label, Kind: x.Kind, Required: x.Required,
			Class: c, Options: strings.Join(x.Options, "\n"), Text: x.Text})
	}
	return out
}

// fieldKey makes a field key from a label: lower-case letters, digits and
// underscores, starting with a letter, not already used.
func fieldKey(label string, used map[string]bool) string {
	var b strings.Builder
	under := false
	for _, c := range strings.ToLower(label) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
			under = false
		case !under && b.Len() > 0:
			b.WriteByte('_')
			under = true
		}
	}
	k := strings.TrimRight(b.String(), "_")
	if k == "" {
		k = "item"
	}
	if k[0] >= '0' && k[0] <= '9' {
		k = "f_" + k
	}
	if len(k) > formsMaxKey {
		k = strings.TrimRight(k[:formsMaxKey], "_")
	}
	base := k
	for n := 2; used[k]; n++ {
		k = base + "_" + strconv.Itoa(n)
	}
	used[k] = true
	return k
}

// parseDraft reads the editor's rows. It returns the definition to save,
// the rows as typed (for showing again), and a problem to show, or "".
func parseDraft(form url.Values) (coreclient.FormDefinition, formsTemplateView, string) {
	n, err := strconv.Atoi(form.Get("n"))
	if err != nil || n < 0 {
		n = 0
	}
	if n > formsMaxFields+formsBlankRows {
		n = formsMaxFields + formsBlankRows
	}
	v := formsTemplateView{Signature: form.Get("signature"), Statement: strings.TrimSpace(form.Get("statement"))}
	if v.Signature != "one_signer" {
		v.Signature, v.Statement = "none", ""
	}
	used := map[string]bool{}
	var problem string
	type item struct {
		row   draftRow
		field coreclient.FormField
	}
	var items []item
	for i := 0; i < n; i++ {
		p := "f" + strconv.Itoa(i) + "_"
		row := draftRow{Key: strings.TrimSpace(form.Get(p + "key")), Label: strings.TrimSpace(form.Get(p + "label")),
			Kind: form.Get(p + "kind"), Required: form.Get(p+"required") == "1", Class: form.Get(p + "class"),
			Options: form.Get(p + "options"), Text: strings.TrimSpace(form.Get(p + "text"))}
		if form.Get(p+"remove") == "1" || (row.Key == "" && row.Label == "" && row.Text == "") {
			continue
		}
		row.Order, err = strconv.Atoi(strings.TrimSpace(form.Get(p + "order")))
		if err != nil {
			row.Order = i + 1
		}
		if row.Key != "" {
			used[row.Key] = true
		}
		items = append(items, item{row: row})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].row.Order < items[j].row.Order })
	d := coreclient.FormDefinition{Signature: v.Signature, Statement: v.Statement}
	answered := 0
	for i := range items {
		row := &items[i].row
		if row.Key == "" {
			row.Key = fieldKey(row.Label, used)
		}
		row.Order = i + 1
		fd := coreclient.FormField{Key: row.Key, Label: row.Label, Kind: row.Kind}
		switch row.Kind {
		case "info":
			fd.Text = row.Text
			row.Required, row.Class, row.Options = false, "", ""
			if row.Text == "" && problem == "" {
				problem = "Text to read needs its text."
			}
		case "text", "longtext", "date", "choice", "yesno":
			answered++
			fd.Required = row.Required
			c, err := strconv.Atoi(row.Class)
			if err != nil || c < 1 || c > 3 {
				c, row.Class = 1, "1"
			}
			fd.Class = c
			row.Text = ""
			if row.Kind == "choice" {
				for _, o := range strings.Split(row.Options, "\n") {
					if o = strings.TrimSpace(o); o != "" {
						fd.Options = append(fd.Options, o)
					}
				}
				if len(fd.Options) == 0 && problem == "" {
					problem = "Pick one needs its choices, one per line."
				}
			} else {
				row.Options = ""
			}
		default:
			row.Kind = "text"
			if problem == "" {
				problem = "Pick a kind for every item."
			}
		}
		if row.Label == "" && problem == "" {
			problem = "Every item needs a label."
		}
		d.Fields = append(d.Fields, fd)
		v.Rows = append(v.Rows, *row)
	}
	switch {
	case problem != "":
	case answered == 0:
		problem = "A form needs at least one item to answer."
	case len(d.Fields) > formsMaxFields:
		problem = "A form can have up to 100 items."
	}
	return d, v, problem
}

func (h *liveHandler) formsSaveDraft(w http.ResponseWriter, r *http.Request, f formsAPI, id string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	d, typed, problem := parseDraft(r.PostForm)
	if problem != "" {
		h.formsTemplatePage(w, r, f, id, "", problem, &typed)
		return
	}
	if err := f.SaveFormDraft(r.Context(), id, d); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.formsTemplatePage(w, r, f, id, "", friendly(err), &typed)
		return
	}
	redirect(w, "/forms/templates/"+url.PathEscape(id)+"?notice=saved")
}

func (h *liveHandler) formsTemplateStep(w http.ResponseWriter, r *http.Request, f formsAPI, id, step string) {
	back := "/forms/templates/" + url.PathEscape(id)
	var err error
	if step == "publish" {
		_, err = f.PublishFormTemplate(r.Context(), id)
	} else {
		err = f.RetireFormTemplate(r.Context(), id)
	}
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.formsTemplatePage(w, r, f, id, "", friendly(err), nil)
		return
	}
	if step == "publish" {
		redirect(w, back+"?notice=published")
		return
	}
	redirect(w, back+"?notice=retired")
}

// ---- One form: fill, submit, sign, check, PDF, void, links ----

// fillField is one item of a form with its answer.
type fillField struct {
	coreclient.FormField
	Value string
}

type formsLinkRow struct {
	coreclient.SignLinkStatus
	Pill string
}

// formsResponseState is what one showing of a form carries besides the
// server's answers: notices, a made link and what was typed.
type formsResponseState struct {
	Made          *madeLink
	Notice, Error string
	// Typed are answers as typed, kept after a refused save.
	Typed map[string]string
	// SignerKind and TypedName are the sign form as typed.
	SignerKind, TypedName string
}

type formsResponseView struct {
	Full       coreclient.FormFull
	Pill       string
	CustomerID string
	Customer   string
	Fields     []fillField
	Fill       bool
	Signs      bool
	CanSign    bool
	CanLink    bool
	CanAmend   bool
	Terms      *coreclient.FormSignTerms
	SignerName string
	SignerKind string
	TypedName  string
	Links      []formsLinkRow
	Made       *madeLink
	Reasons    []formsOpt
}

func (h *liveHandler) formsResponsePage(w http.ResponseWriter, r *http.Request, f formsAPI, id string, st formsResponseState) {
	ctx := r.Context()
	_, me := h.state()
	full, err := f.FormResponse(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		msg := friendly(err)
		if formsOffErr(err) {
			msg = "Not found, or forms are off on this server."
		}
		h.render(w, r, "message", pageView{Title: "Forms", Me: me, Nav: "forms", Error: msg})
		return
	}
	resp := full.Response
	v := formsResponseView{Full: full, Pill: formsPill(resp.Status), Made: st.Made, Reasons: formsVoidReasons,
		SignerKind: st.SignerKind, TypedName: st.TypedName}
	if v.SignerKind != "in_person" {
		v.SignerKind = "staff"
	}
	if resp.OwnerType == formsOwnerType {
		_, names := h.customerNames(ctx)
		v.CustomerID, v.Customer = resp.OwnerID, msgName(names, resp.OwnerID, "Customer")
	}
	answers := full.Answers
	if st.Typed != nil {
		answers = st.Typed
	}
	for _, x := range full.Version.Definition.Fields {
		v.Fields = append(v.Fields, fillField{FormField: x, Value: answers[x.Key]})
	}
	v.Signs = full.Version.Definition.Signature == "one_signer"
	v.Fill = resp.Status == "draft"
	v.CanSign = v.Signs && resp.Status == "submitted"
	v.CanLink = v.Signs && v.CustomerID != "" && (resp.Status == "draft" || resp.Status == "submitted")
	v.CanAmend = (resp.Status == "submitted" || resp.Status == "signed") && resp.AmendedBy == ""
	page := pageView{Title: "Forms", Me: me, Nav: "forms", Notice: st.Notice, Error: st.Error, Data: &v}
	if v.CanSign {
		t, err := f.FormSignTerms(ctx)
		if err != nil {
			if h.signedOutOn(err) {
				h.fail(w, r, err)
				return
			}
			v.CanSign = false
			if page.Error == "" {
				page.Error = "The signing terms could not be read, so it cannot be signed here now."
			}
		} else {
			v.Terms = &t
		}
	}
	if s := full.Signature; s != nil && s.SignerUserID != "" {
		v.SignerName = "a staff member"
		if s.SignerUserID == me.UserID {
			v.SignerName = "you"
		} else if list, err := h.api.Staff(ctx); err == nil {
			for _, x := range list {
				if x.ID == s.SignerUserID {
					v.SignerName = x.DisplayName
				}
			}
		}
	}
	if v.Signs && v.CustomerID != "" {
		// A failed list shows no links; making one still works.
		if links, err := f.SignLinks(ctx, v.CustomerID); err == nil {
			for _, l := range links {
				if l.RefID == resp.ID {
					v.Links = append(v.Links, formsLinkRow{SignLinkStatus: l, Pill: statePill(l.State)})
				}
			}
		} else if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
	}
	h.render(w, r, "forms_response", page)
}

// formsResponseAction runs one of a form's buttons.
func (h *liveHandler) formsResponseAction(w http.ResponseWriter, r *http.Request, f formsAPI, id, action string) {
	if err := r.ParseForm(); err != nil {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	ctx := r.Context()
	back := "/forms/responses/" + url.PathEscape(id)
	// failed shows the form again with err's text, or signs out.
	failed := func(err error, st formsResponseState) {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if st.Error == "" {
			st.Error = friendly(err)
		}
		h.formsResponsePage(w, r, f, id, st)
	}
	switch action {
	case "answers":
		typed := map[string]string{}
		answers := map[string]string{}
		for k, vs := range r.PostForm {
			key, ok := strings.CutPrefix(k, "a_")
			if !ok || len(vs) == 0 {
				continue
			}
			typed[key] = vs[0]
			if s := strings.TrimSpace(vs[0]); s != "" {
				answers[key] = s
			}
		}
		if err := f.SaveFormAnswers(ctx, id, answers); err != nil {
			failed(err, formsResponseState{Typed: typed})
			return
		}
		if r.FormValue("submit") != "1" {
			redirect(w, back+"?notice=answers")
			return
		}
		if err := f.SubmitFormResponse(ctx, id); err != nil {
			st := formsResponseState{Typed: typed}
			var api *coreclient.APIError
			if errors.As(err, &api) && api.Status == http.StatusBadRequest {
				st.Error = "Saved, but not submitted: an item is missing or not right. Check the items marked required."
			}
			failed(err, st)
			return
		}
		redirect(w, back+"?notice=submitted")
	case "sign":
		st := formsResponseState{SignerKind: r.FormValue("signer_kind"), TypedName: r.FormValue("typed_name")}
		name, ok := checkText(st.TypedName, formsMaxTypedName)
		switch {
		case st.SignerKind != "staff" && st.SignerKind != "in_person":
			st.Error = "Say who is signing."
		case !ok || strings.ContainsAny(name, "\r\n"):
			st.Error = "Type the signer's full name, up to 200 characters."
		case r.FormValue("consent") != "1":
			st.Error = "The signer must agree to the wording above before signing."
		}
		if st.Error != "" {
			h.formsResponsePage(w, r, f, id, st)
			return
		}
		if _, err := f.SignFormResponse(ctx, id, st.SignerKind, name, true); err != nil {
			failed(err, st)
			return
		}
		redirect(w, back+"?notice=signed")
	case "verify":
		c, err := f.VerifyFormResponse(ctx, id)
		if err != nil {
			failed(err, formsResponseState{})
			return
		}
		switch {
		case !c.Match:
			redirect(w, back+"?error=mismatch")
		case c.PDFMatch != nil && !*c.PDFMatch:
			redirect(w, back+"?error=pdf_mismatch")
		default:
			redirect(w, back+"?notice=verified")
		}
	case "pdf":
		if _, err := f.MakeFormPDF(ctx, id); err != nil {
			failed(err, formsResponseState{})
			return
		}
		redirect(w, back+"?notice=pdf")
	case "void":
		reason := r.FormValue("reason")
		known := false
		for _, o := range formsVoidReasons {
			known = known || o.Value == reason
		}
		if !known {
			h.formsResponsePage(w, r, f, id, formsResponseState{Error: "Pick why it is void."})
			return
		}
		if err := f.VoidFormResponse(ctx, id, reason); err != nil {
			failed(err, formsResponseState{})
			return
		}
		redirect(w, back+"?notice=voided")
	case "amend":
		full, err := f.FormResponse(ctx, id)
		if err != nil {
			failed(err, formsResponseState{})
			return
		}
		nid, msg, err := h.formsStartFrom(ctx, f, full.Response.TemplateID, full.Response.OwnerID, id)
		if err != nil {
			failed(err, formsResponseState{Error: msg})
			return
		}
		redirect(w, "/forms/responses/"+url.PathEscape(nid))
	case "link":
		h.formsMakeLink(w, r, f, id, failed)
	case "revoke":
		if err := f.RevokePortalLink(ctx, strings.TrimSpace(r.FormValue("link_id"))); err != nil {
			if h.signedOutOn(err) {
				h.fail(w, r, err)
				return
			}
			redirect(w, back+"?error=failed")
			return
		}
		redirect(w, back+"?notice=revoked")
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

// formsMakeLink makes a link for the customer to fill in and sign the form
// through the portal, and shows its address once, as the Portal page does.
func (h *liveHandler) formsMakeLink(w http.ResponseWriter, r *http.Request, f formsAPI, id string, failed func(error, formsResponseState)) {
	ctx := r.Context()
	days := 0
	if d := strings.TrimSpace(r.FormValue("days")); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 || n > 30 {
			h.formsResponsePage(w, r, f, id, formsResponseState{Error: "Days must be a whole number from 1 to 30, or empty for the business's default."})
			return
		}
		days = n
	}
	full, err := f.FormResponse(ctx, id)
	if err != nil {
		failed(err, formsResponseState{})
		return
	}
	if full.Response.OwnerType != formsOwnerType {
		h.formsResponsePage(w, r, f, id, formsResponseState{Error: "Only a customer's form can be sent for signing."})
		return
	}
	link, err := f.MakeSignLink(ctx, full.Response.OwnerID, id, days)
	if err != nil {
		st := formsResponseState{}
		if portalLinksOffErr(err) {
			st.Error = portalLinksOff
		}
		failed(err, st)
		return
	}
	address := link.URL
	if address == "" {
		address = link.Path
	}
	_, me := h.state()
	made := madeLink{Address: address, Expires: link.ExpiresAt.In(h.loc).Format("2 Jan 2006 15:04"), LinkID: link.LinkID}
	back := "/forms/responses/" + url.PathEscape(id)
	held, err := h.holdMadeLink(me.UserID, id, made)
	if err != nil {
		// No random id: the link exists but cannot be shown safely.
		redirect(w, back+"?error=failed")
		return
	}
	redirect(w, back+"?made="+held)
}

func init() {
	livePages["forms"] = `{{define "content"}}{{$d := .Data}}<h1>Forms</h1>
{{if $d.Off}}<p class="empty">Forms are off on this server. When they run, form templates and customers' forms show here.</p>{{else}}
<p class="hint">Forms a customer fills in, and signs when the form asks for it. A template is edited as a draft; publishing freezes it as a version, and each form keeps the version it started on.</p>
<section class="panel">
  <h2>A customer's forms</h2>
  {{if $d.Customers}}<form class="inline" method="get" action="/forms">
    <select name="customer"><option value="">Pick a customer</option>{{range $d.Customers}}<option value="{{.ID}}"{{if eq .ID $d.CustomerID}} selected{{end}}>{{.Label}}</option>{{end}}</select>
    <button type="submit" class="quiet">Show</button>
  </form>{{else}}<p class="empty">No customers you may see.</p>{{end}}
  {{if $d.CustomerID}}<h3>{{$d.Customer}}</h3>
  {{if $d.Responses}}<table><thead><tr><th>Form</th><th>Version</th><th>Started</th><th>State</th></tr></thead><tbody>
  {{range $d.Responses}}<tr><td class="name"><a href="/forms/responses/{{.ID}}">{{.TemplateName}}</a>{{if .Amends}} <span class="hint">(corrected copy)</span>{{end}}</td>
    <td>{{.Version}}</td><td>{{stamp .CreatedAt}}</td><td><span class="pill {{.Pill}}">{{.Status}}</span></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No forms yet.</p>{{end}}
  {{if $d.Active}}<form class="inline" method="post" action="/forms/responses">
    <input type="hidden" name="customer_id" value="{{$d.CustomerID}}">
    <select name="template_id">{{range $d.Active}}<option value="{{.ID}}">{{.Name}}</option>{{end}}</select>
    <button type="submit">Start a form</button>
  </form>{{else}}<p class="empty">No forms to start: publish a template first.</p>{{end}}{{end}}
</section>
<section class="panel">
  <h2>Templates</h2>
  {{if $d.Templates}}<table><thead><tr><th>Name</th><th>Made</th><th>State</th></tr></thead><tbody>
  {{range $d.Templates}}<tr><td class="name"><a href="/forms/templates/{{.ID}}">{{.Name}}</a>{{if .Draft}} <span class="hint">(draft waiting)</span>{{end}}</td>
    <td>{{stamp .CreatedAt}}</td><td><span class="pill {{if eq .Status "active"}}confirmed{{else}}archived{{end}}">{{.Status}}</span></td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">No templates yet.</p>{{end}}
  {{if $d.Admin}}<form class="inline" method="post" action="/forms/templates">
    <input name="name" maxlength="200" required placeholder="New template name" value="{{$d.NewName}}">
    <button type="submit">Make template</button>
  </form>{{end}}
</section>
{{end}}{{end}}`
	livePages["forms_template"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/forms">Forms</a></div>
<h1>{{$d.T.Name}} <span class="pill {{if eq $d.T.Status "active"}}confirmed{{else}}archived{{end}}">{{$d.T.Status}}</span></h1>
<section class="panel">
  <h2>Versions</h2>
  {{if $d.Versions}}<table><thead><tr><th>Version</th><th>Published</th><th>Items</th><th>Signed</th></tr></thead><tbody>
  {{range $d.Versions}}<tr><td>{{.Version}}</td><td>{{stamp .PublishedAt}}</td><td>{{len .Definition.Fields}}</td><td>{{if eq .Definition.Signature "one_signer"}}Yes{{else}}No{{end}}</td></tr>
  {{end}}</tbody></table>{{else}}<p class="empty">Nothing published yet.</p>{{end}}
</section>
{{if $d.Admin}}{{if eq $d.T.Status "active"}}<section class="panel">
  <h2>Draft</h2>
  {{if $d.FromVersion}}<p class="hint">No draft yet: this starts from version {{$d.FromVersion}}. Saving makes it the draft.</p>{{end}}
  <p class="hint">Items show in the order of their numbers. Fill in an empty row to add an item; tick Remove to drop one. Published versions never change.</p>
  <form class="record" method="post" action="/forms/templates/{{$d.T.ID}}/draft">
    <input type="hidden" name="n" value="{{$d.N}}">
    {{range $d.Rows}}<fieldset class="span2">
      <input type="hidden" name="f{{.I}}_key" value="{{.Key}}">
      <label>Order <input name="f{{.I}}_order" type="number" min="1" max="999" value="{{.Order}}"></label>
      <label>Label <input name="f{{.I}}_label" maxlength="500" value="{{.Label}}"></label>
      <label>Kind <select name="f{{.I}}_kind">{{$k := .Kind}}{{range $d.Kinds}}<option value="{{.Value}}"{{if eq .Value $k}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
      <label>Kept as <select name="f{{.I}}_class">{{$c := .Class}}{{range $d.Classes}}<option value="{{.Value}}"{{if eq .Value $c}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
      <label><input type="checkbox" name="f{{.I}}_required" value="1"{{if .Required}} checked{{end}}> Required</label>
      <label class="span2">Choices, one per line (Pick one) <textarea name="f{{.I}}_options" rows="2">{{.Options}}</textarea></label>
      <label class="span2">Text (Text to read) <textarea name="f{{.I}}_text" rows="2" maxlength="4000">{{.Text}}</textarea></label>
      {{if .Key}}<label><input type="checkbox" name="f{{.I}}_remove" value="1"> Remove</label>{{end}}
    </fieldset>{{end}}
    <label>Signature <select name="signature">
      <option value="none"{{if eq $d.Signature "none"}} selected{{end}}>Not signed</option>
      <option value="one_signer"{{if eq $d.Signature "one_signer"}} selected{{end}}>Signed by one person</option>
    </select></label>
    <label class="span2">Statement shown above the signature <textarea name="statement" rows="3" maxlength="1000">{{$d.Statement}}</textarea></label>
    <p><button type="submit">Save draft</button></p>
  </form>
  {{if $d.T.Draft}}<form class="inline" method="post" action="/forms/templates/{{$d.T.ID}}/publish"><button type="submit">Publish the saved draft</button> <span class="hint">New forms use it; forms already started keep their version.</span></form>{{end}}
  <form class="inline" method="post" action="/forms/templates/{{$d.T.ID}}/retire"><button type="submit" class="quiet">Retire template</button> <span class="hint">No new forms start from it; the ones already made stay.</span></form>
</section>{{end}}{{else}}<p class="hint">Only an administrator edits templates.</p>{{end}}{{end}}`
	livePages["forms_response"] = `{{define "content"}}{{$d := .Data}}{{$r := $d.Full.Response}}<div class="crumbs"><a href="/forms{{if $d.CustomerID}}?customer={{$d.CustomerID}}{{end}}">Forms</a></div>
<h1>{{$r.TemplateName}} <span class="pill {{$d.Pill}}">{{$r.Status}}</span></h1>
<p class="hint">{{if $d.Customer}}For {{$d.Customer}}. {{end}}Version {{$r.Version}}. Started {{stamp $r.CreatedAt}}.{{if $r.SubmittedAt}} Submitted {{stampp $r.SubmittedAt}}.{{end}}{{if $r.Amends}} A corrected copy of <a href="/forms/responses/{{$r.Amends}}">an earlier form</a>.{{end}}{{if $r.AmendedBy}} Replaced by <a href="/forms/responses/{{$r.AmendedBy}}">a corrected copy</a>.{{end}}</p>
{{if eq $r.Status "voided"}}<p class="hint">Void{{if $r.VoidedAt}} since {{stampp $r.VoidedAt}}{{end}}.</p>{{end}}
{{with $d.Made}}{{if .Gone}}<p class="hint">The new link was shown once and cannot be shown again. To send it again, make a new link.</p>{{else}}<section class="panel">
  <h2>New signing link</h2>
  <p>Copy it now and send it to the customer the way the business usually does. It is shown only this once; if it is lost, close it and make a new one.</p>
  <form class="record" method="get" action="/forms"><label class="span2">Link <textarea id="forms-link" rows="2" readonly>{{.Address}}</textarea></label></form>
  <p><button type="button" data-copy="forms-link">Copy link</button> Open until {{.Expires}}.</p>
</section>{{end}}{{end}}
<section class="panel">
{{if $d.Fill}}<form class="record" method="post" action="/forms/responses/{{$r.ID}}/answers">
  {{range $d.Fields}}{{if eq .Kind "info"}}<p class="span2"><b>{{.Label}}</b><br>{{.Text}}</p>
  {{else}}<label class="span2">{{.Label}}{{if .Required}} (required){{end}}
    {{if eq .Kind "longtext"}}<textarea name="a_{{.Key}}" rows="4" maxlength="10000">{{.Value}}</textarea>
    {{else if eq .Kind "date"}}<input type="date" name="a_{{.Key}}" value="{{.Value}}">
    {{else if eq .Kind "choice"}}{{$v := .Value}}<select name="a_{{.Key}}"><option value=""></option>{{range .Options}}<option{{if eq . $v}} selected{{end}}>{{.}}</option>{{end}}</select>
    {{else if eq .Kind "yesno"}}<select name="a_{{.Key}}"><option value=""></option><option value="yes"{{if eq .Value "yes"}} selected{{end}}>Yes</option><option value="no"{{if eq .Value "no"}} selected{{end}}>No</option></select>
    {{else}}<input name="a_{{.Key}}" maxlength="500" value="{{.Value}}">{{end}}</label>{{end}}
  {{end}}
  <p><button type="submit" name="submit" value="0" class="quiet">Save</button> <button type="submit" name="submit" value="1">Save and submit</button> <span class="hint">Submitted answers are final.</span></p>
</form>
{{else}}<dl>{{range $d.Fields}}{{if eq .Kind "info"}}<dt>{{.Label}}</dt><dd class="hint">{{.Text}}</dd>
  {{else}}<dt>{{.Label}}</dt><dd>{{if eq .Kind "yesno"}}{{if eq .Value "yes"}}Yes{{else if eq .Value "no"}}No{{end}}{{else}}{{.Value}}{{end}}</dd>{{end}}{{end}}</dl>{{end}}
</section>
{{with $d.Full.Signature}}<section class="panel">
  <h2>Signature</h2>
  <p>Signed {{stamp .SignedAt}}{{if eq .SignerKind "portal"}} by the customer through a portal link{{else if eq .SignerKind "in_person"}} in person, recorded by {{$d.SignerName}}{{else}} by {{$d.SignerName}}{{end}}.{{if .Mark}}{{if .Mark.TypedName}} Typed name: {{.Mark.TypedName}}.{{end}}{{end}}</p>
  <p class="hint">Agreed to: {{.ConsentText}}</p>
  <p class="hint">Document hash {{.DocumentSHA256}}. {{if .PDFDocumentID}}The signed PDF is with the customer's documents.{{else}}No signed PDF stored yet.{{end}}</p>
  <form class="inline" method="post" action="/forms/responses/{{$r.ID}}/verify"><button type="submit" class="quiet">Check the record against the signature</button></form>
  {{if not .PDFDocumentID}}<form class="inline" method="post" action="/forms/responses/{{$r.ID}}/pdf"><button type="submit" class="quiet">Make the signed PDF</button></form>{{end}}
</section>{{end}}
{{if $d.CanSign}}<section class="panel">
  <h2>Sign</h2>
  {{if $d.Full.Version.Definition.Statement}}<p>{{$d.Full.Version.Definition.Statement}}</p>{{end}}
  {{if $d.Terms.Typed}}<form class="record" method="post" action="/forms/responses/{{$r.ID}}/sign">
    <label class="span2"><input type="radio" name="signer_kind" value="staff"{{if eq $d.SignerKind "staff"}} checked{{end}}> I am signing it myself</label>
    <label class="span2"><input type="radio" name="signer_kind" value="in_person"{{if eq $d.SignerKind "in_person"}} checked{{end}}> The person is here and types their own name</label>
    <label class="span2">Full name <input name="typed_name" maxlength="200" required value="{{$d.TypedName}}"></label>
    <label class="span2"><input type="checkbox" name="consent" value="1" required> {{$d.Terms.ConsentText}}</label>
    <p><button type="submit">Sign</button></p>
  </form>{{else}}<p class="empty">This business takes drawn signatures only, which the window cannot take yet. Send a signing link instead.</p>{{end}}
</section>{{end}}
{{if $d.CanLink}}<section class="panel">
  <h2>Send for signing</h2>
  <p class="hint">A single-use link for the customer to {{if $d.Fill}}fill in and {{end}}sign this form in the portal. The portal asks for their date of birth first.</p>
  <form class="inline" method="post" action="/forms/responses/{{$r.ID}}/link">
    <input name="days" type="number" min="1" max="30" placeholder="days">
    <button type="submit">Make signing link</button>
  </form>
  {{if $d.Links}}<table><thead><tr><th>Made</th><th>Open until</th><th>State</th><th></th></tr></thead><tbody>
  {{range $d.Links}}<tr><td>{{stamp .CreatedAt}}</td><td>{{stamp .ExpiresAt}}</td><td><span class="pill {{.Pill}}">{{.State}}</span></td>
    <td>{{if eq .State "open"}}<form class="inline" method="post" action="/forms/responses/{{$r.ID}}/revoke"><input type="hidden" name="link_id" value="{{.LinkID}}"><button type="submit" class="quiet">Close link</button></form>{{end}}</td></tr>
  {{end}}</tbody></table>{{end}}
</section>{{end}}
{{if ne $r.Status "voided"}}<section class="panel">
  <h2>Correct or void</h2>
  {{if $d.CanAmend}}<form class="inline" method="post" action="/forms/responses/{{$r.ID}}/amend"><button type="submit" class="quiet">Start a corrected copy</button> <span class="hint">The new form replaces this one; this one stays on record.</span></form>{{end}}
  <form class="inline" method="post" action="/forms/responses/{{$r.ID}}/void">
    <select name="reason"><option value="">Why void?</option>{{range $d.Reasons}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select>
    <button type="submit" class="quiet">Void</button>
  </form>
</section>{{end}}{{end}}`
}
