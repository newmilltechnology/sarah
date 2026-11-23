// Package formshttp is the forms module's staff routes under /v1/forms. The
// server runs its own session check before a handler gets the actor; the
// service decides who may do what and audits it. Errors reach the client as
// a code, and for a refused answer the field key and a fixed problem name,
// never a value.
package formshttp

import (
	"errors"
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	"newmill-platform/internal/phiguard"
)

// Body limits.
const (
	DraftBodyBytes   = 256 << 10
	AnswersBodyBytes = 256 << 10
	SignBodyBytes    = 512 << 10
)

// Routes are the module's routes; none when svc is nil.
func Routes(svc *formsvc.Service) []apihttp.Route {
	if svc == nil {
		return nil
	}
	h := handlers{svc: svc}
	return []apihttp.Route{
		{Pattern: "GET /v1/forms/templates", Handler: h.templates},
		{Pattern: "POST /v1/forms/templates", Handler: h.createTemplate},
		{Pattern: "GET /v1/forms/templates/{id}", Handler: h.template},
		{Pattern: "PUT /v1/forms/templates/{id}/draft", Handler: h.saveDraft, MaxBody: DraftBodyBytes},
		{Pattern: "POST /v1/forms/templates/{id}/publish", Handler: h.publish},
		{Pattern: "POST /v1/forms/templates/{id}/retire", Handler: h.retire},
		{Pattern: "GET /v1/forms/versions/{id}", Handler: h.version},
		{Pattern: "GET /v1/forms/sign-terms", Handler: h.signTerms},
		{Pattern: "POST /v1/forms/responses", Handler: h.start},
		{Pattern: "GET /v1/forms/responses", Handler: h.list},
		{Pattern: "GET /v1/forms/responses/{id}", Handler: h.get},
		{Pattern: "PUT /v1/forms/responses/{id}/answers", Handler: h.saveAnswers, MaxBody: AnswersBodyBytes},
		{Pattern: "POST /v1/forms/responses/{id}/submit", Handler: h.submit},
		{Pattern: "POST /v1/forms/responses/{id}/sign", Handler: h.sign, MaxBody: SignBodyBytes},
		{Pattern: "GET /v1/forms/responses/{id}/verify", Handler: h.verify},
		{Pattern: "POST /v1/forms/responses/{id}/pdf", Handler: h.makePDF},
		{Pattern: "POST /v1/forms/responses/{id}/void", Handler: h.void},
	}
}

type handlers struct{ svc *formsvc.Service }

// writeErr writes a service error: an answer problem as invalid with its
// field key and problem, anything else as its code.
func writeErr(w http.ResponseWriter, err error) {
	var ap *formsvc.AnswerProblem
	if errors.As(err, &ap) {
		apihttp.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": string(phiguard.ErrInvalid),
			"field": ap.Key, "problem": ap.Problem})
		return
	}
	apihttp.WriteServiceError(w, err)
}

func bad(w http.ResponseWriter) { apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid) }

// ---- JSON shapes ----

type templateJSON struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`
	Draft     *forms.Definition `json:"draft,omitempty"`
	DraftBy   string            `json:"draft_by,omitempty"`
	DraftAt   *time.Time        `json:"draft_at,omitempty"`
	CreatedBy string            `json:"created_by"`
	CreatedAt time.Time         `json:"created_at"`
}

func templateOut(t forms.Template) templateJSON {
	return templateJSON{ID: t.ID, Name: t.Name, Status: t.Status, Draft: t.Draft, DraftBy: t.DraftBy, DraftAt: t.DraftAt,
		CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt}
}

type versionJSON struct {
	ID               string           `json:"id"`
	TemplateID       string           `json:"template_id"`
	TemplateName     string           `json:"template_name"`
	Version          int              `json:"version"`
	Definition       forms.Definition `json:"definition"`
	DefinitionSHA256 string           `json:"definition_sha256"`
	PublishedBy      string           `json:"published_by"`
	PublishedAt      time.Time        `json:"published_at"`
}

func versionOut(v forms.Version) versionJSON {
	return versionJSON{ID: v.ID, TemplateID: v.TemplateID, TemplateName: v.TemplateName, Version: v.Version,
		Definition: v.Definition, DefinitionSHA256: v.DefinitionSHA256, PublishedBy: v.PublishedBy, PublishedAt: v.PublishedAt}
}

type responseJSON struct {
	ID           string     `json:"id"`
	TemplateID   string     `json:"template_id"`
	TemplateName string     `json:"template_name"`
	VersionID    string     `json:"version_id"`
	Version      int        `json:"version"`
	OwnerType    string     `json:"owner_type"`
	OwnerID      string     `json:"owner_id"`
	Class        int        `json:"class"`
	Status       string     `json:"status"`
	Amends       string     `json:"amends,omitempty"`
	AmendedBy    string     `json:"amended_by,omitempty"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	SubmittedAt  *time.Time `json:"submitted_at,omitempty"`
	SignedAt     *time.Time `json:"signed_at,omitempty"`
	VoidedBy     string     `json:"voided_by,omitempty"`
	VoidedAt     *time.Time `json:"voided_at,omitempty"`
	VoidReason   string     `json:"void_reason,omitempty"`
}

func responseOut(r forms.Response) responseJSON {
	return responseJSON{ID: r.ID, TemplateID: r.TemplateID, TemplateName: r.TemplateName, VersionID: r.VersionID,
		Version: r.Version, OwnerType: r.OwnerType, OwnerID: r.OwnerID, Class: int(r.Class), Status: r.Status,
		Amends: r.Amends, AmendedBy: r.AmendedBy, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
		SubmittedAt: r.SubmittedAt, SignedAt: r.SignedAt, VoidedBy: r.VoidedBy, VoidedAt: r.VoidedAt, VoidReason: r.VoidReason}
}

type signatureJSON struct {
	ID             string      `json:"id"`
	Kind           string      `json:"kind"`
	SignerKind     string      `json:"signer_kind"`
	SignerUserID   string      `json:"signer_user_id,omitempty"`
	PortalLinkID   string      `json:"portal_link_id,omitempty"`
	IdentityCheck  string      `json:"identity_check"`
	ConsentText    string      `json:"consent_text"`
	DocumentSHA256 string      `json:"document_sha256"`
	PDFDocumentID  string      `json:"pdf_document_id,omitempty"`
	PDFSHA256      string      `json:"pdf_sha256,omitempty"`
	SignedAt       time.Time   `json:"signed_at"`
	Mark           *forms.Mark `json:"mark,omitempty"`
}

func signatureOut(s forms.Signature, m *forms.Mark) signatureJSON {
	return signatureJSON{ID: s.ID, Kind: s.Kind, SignerKind: s.SignerKind, SignerUserID: s.SignerUserID,
		PortalLinkID: s.PortalLinkID, IdentityCheck: s.IdentityCheck, ConsentText: s.ConsentText, DocumentSHA256: s.DocumentSHA256,
		PDFDocumentID: s.PDFDocumentID, PDFSHA256: s.PDFSHA256, SignedAt: s.SignedAt, Mark: m}
}

// ---- Templates ----

func (h handlers) templates(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	ts, err := h.svc.Templates(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]templateJSON, 0, len(ts))
	for _, t := range ts {
		out = append(out, templateOut(t))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"templates": out})
}

func (h handlers) createTemplate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in struct {
		Name string `json:"name"`
	}
	if !apihttp.DecodeJSON(w, r, &in, apihttp.DefaultBodyBytes) {
		bad(w)
		return
	}
	t, err := h.svc.CreateTemplate(r.Context(), a, in.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: t.ID})
}

func (h handlers) template(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	t, vs, err := h.svc.Template(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]versionJSON, 0, len(vs))
	for _, v := range vs {
		out = append(out, versionOut(v))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"template": templateOut(t), "versions": out})
}

func (h handlers) saveDraft(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in forms.Definition
	if !apihttp.DecodeJSON(w, r, &in, DraftBodyBytes) {
		bad(w)
		return
	}
	if _, err := h.svc.SaveDraft(r.Context(), a, id, in); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) publish(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.Publish(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"version": versionOut(v)})
}

func (h handlers) retire(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := h.svc.Retire(r.Context(), a, id); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) version(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.Version(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"version": versionOut(v)})
}

// ---- Responses ----

func (h handlers) start(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in struct {
		VersionID string `json:"version_id"`
		OwnerType string `json:"owner_type"`
		OwnerID   string `json:"owner_id"`
		Amends    string `json:"amends"`
	}
	if !apihttp.DecodeJSON(w, r, &in, apihttp.DefaultBodyBytes) {
		bad(w)
		return
	}
	resp, err := h.svc.StartResponse(r.Context(), a, formsvc.StartInput{VersionID: in.VersionID, OwnerType: in.OwnerType,
		OwnerID: in.OwnerID, Amends: in.Amends})
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: resp.ID})
}

func (h handlers) list(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	if len(q["owner_type"]) != 1 || len(q["owner_id"]) != 1 {
		bad(w)
		return
	}
	rs, err := h.svc.List(r.Context(), a, q.Get("owner_type"), q.Get("owner_id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]responseJSON, 0, len(rs))
	for _, x := range rs {
		out = append(out, responseOut(x))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"responses": out})
}

func (h handlers) get(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	f, err := h.svc.Get(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	body := map[string]any{"response": responseOut(f.Response), "version": versionOut(f.Version),
		"answers": map[string]string(f.Answers)}
	if f.Signature != nil {
		body["signature"] = signatureOut(*f.Signature, f.Mark)
	}
	apihttp.WriteJSON(w, http.StatusOK, body)
}

func (h handlers) saveAnswers(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Answers map[string]string `json:"answers"`
	}
	if !apihttp.DecodeJSON(w, r, &in, AnswersBodyBytes) || in.Answers == nil {
		bad(w)
		return
	}
	if err := h.svc.SaveAnswers(r.Context(), a, id, forms.Answers(in.Answers)); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) submit(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := h.svc.Submit(r.Context(), a, id); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h handlers) sign(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind       string          `json:"kind"`
		TypedName  string          `json:"typed_name"`
		Strokes    [][]forms.Point `json:"strokes"`
		Consent    bool            `json:"consent"`
		SignerKind string          `json:"signer_kind"`
	}
	if !apihttp.DecodeJSON(w, r, &in, SignBodyBytes) {
		bad(w)
		return
	}
	sig, err := h.svc.Sign(r.Context(), a, id, formsvc.SignInput{
		Mark:       forms.Mark{Kind: in.Kind, TypedName: in.TypedName, Strokes: in.Strokes},
		SignerKind: in.SignerKind, Consent: in.Consent})
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"signature": signatureOut(sig, nil)})
}

// signTerms answers the consent wording and the allowed marks, for a
// signing page to show before anyone signs.
func (h handlers) signTerms(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	t, err := h.svc.SignTerms(r.Context(), a)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"consent_text": t.ConsentText, "typed": t.Typed, "drawn": t.Drawn})
}

func (h handlers) verify(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, err := h.svc.Verify(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := map[string]any{"match": c.Match}
	if c.PDF != nil {
		out["pdf_match"] = *c.PDF
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

// makePDF makes the signed PDF of a signed response that has none: one
// signed through a portal link, or one whose PDF failed when it was signed.
func (h handlers) makePDF(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	sig, err := h.svc.MakePDF(r.Context(), a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"signature": signatureOut(sig, nil)})
}

func (h handlers) void(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if !apihttp.DecodeJSON(w, r, &in, apihttp.DefaultBodyBytes) {
		bad(w)
		return
	}
	if err := h.svc.Void(r.Context(), a, id, in.Reason); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}
