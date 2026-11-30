//go:build !assembly || m_forms

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The forms staff calls (/v1/forms/...), and the portal's generic link call
// for the forms.sign purpose. The server mounts the forms routes when it
// carries the forms module; when it does not, they answer 404. Answers and
// signers' names are customer content: the window shows them and keeps
// them nowhere.

// FormField is one item of a form.
type FormField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
	Class    int      `json:"class,omitempty"`
	Text     string   `json:"text,omitempty"`
}

// FormDefinition is a template's draft or a version's frozen form.
type FormDefinition struct {
	Fields    []FormField `json:"fields"`
	Signature string      `json:"signature"`
	Statement string      `json:"statement,omitempty"`
}

// FormTemplate is a named form with at most one draft.
type FormTemplate struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Status    string          `json:"status"`
	Draft     *FormDefinition `json:"draft,omitempty"`
	DraftAt   *time.Time      `json:"draft_at,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// FormVersion is a published, frozen version of a template.
type FormVersion struct {
	ID               string         `json:"id"`
	TemplateID       string         `json:"template_id"`
	TemplateName     string         `json:"template_name"`
	Version          int            `json:"version"`
	Definition       FormDefinition `json:"definition"`
	DefinitionSHA256 string         `json:"definition_sha256"`
	PublishedAt      time.Time      `json:"published_at"`
}

// FormResponse is one filling of a version, on one owner record.
type FormResponse struct {
	ID           string     `json:"id"`
	TemplateID   string     `json:"template_id"`
	TemplateName string     `json:"template_name"`
	VersionID    string     `json:"version_id"`
	Version      int        `json:"version"`
	OwnerType    string     `json:"owner_type"`
	OwnerID      string     `json:"owner_id"`
	Status       string     `json:"status"`
	Amends       string     `json:"amends,omitempty"`
	AmendedBy    string     `json:"amended_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	SubmittedAt  *time.Time `json:"submitted_at,omitempty"`
	SignedAt     *time.Time `json:"signed_at,omitempty"`
	VoidedAt     *time.Time `json:"voided_at,omitempty"`
	VoidReason   string     `json:"void_reason,omitempty"`
}

// FormMark is what a signer made: a typed name or drawn strokes.
type FormMark struct {
	Kind      string     `json:"kind"`
	TypedName string     `json:"typed_name,omitempty"`
	Strokes   [][][2]int `json:"strokes,omitempty"`
}

// FormSignature is the record of a signing.
type FormSignature struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	SignerKind     string    `json:"signer_kind"`
	SignerUserID   string    `json:"signer_user_id,omitempty"`
	PortalLinkID   string    `json:"portal_link_id,omitempty"`
	IdentityCheck  string    `json:"identity_check"`
	ConsentText    string    `json:"consent_text"`
	DocumentSHA256 string    `json:"document_sha256"`
	PDFDocumentID  string    `json:"pdf_document_id,omitempty"`
	SignedAt       time.Time `json:"signed_at"`
	Mark           *FormMark `json:"mark,omitempty"`
}

// FormFull is a response as a reader sees it.
type FormFull struct {
	Response  FormResponse      `json:"response"`
	Version   FormVersion       `json:"version"`
	Answers   map[string]string `json:"answers"`
	Signature *FormSignature    `json:"signature,omitempty"`
}

// FormCheck is the result of verifying a signed response.
type FormCheck struct {
	Match    bool  `json:"match"`
	PDFMatch *bool `json:"pdf_match,omitempty"`
}

// SignLink is a new forms.sign portal link. URL (or Path) carries the
// token: shown once, to give to the person.
type SignLink struct {
	LinkID    string    `json:"link_id"`
	RefID     string    `json:"ref_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Path      string    `json:"path"`
	URL       string    `json:"url,omitempty"`
}

// SignLinkStatus is a forms.sign link without its token.
type SignLinkStatus struct {
	LinkID    string    `json:"link_id"`
	RefID     string    `json:"ref_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	State     string    `json:"state"`
}

// FormSignTerms is what a signing page shows before anyone signs: the
// business's consent wording, recorded with the signature, and the marks
// it allows.
type FormSignTerms struct {
	ConsentText string `json:"consent_text"`
	Typed       bool   `json:"typed"`
	Drawn       bool   `json:"drawn"`
}

// FormSignPurpose is the portal link purpose of signing a form.
const FormSignPurpose = "forms.sign"

// FormTemplates lists the business's templates.
func (c *Client) FormTemplates(ctx context.Context) ([]FormTemplate, error) {
	var out struct {
		Templates []FormTemplate `json:"templates"`
	}
	return out.Templates, c.call(ctx, http.MethodGet, "/v1/forms/templates", nil, nil, &out)
}

// CreateFormTemplate files a new template with no draft and returns its id.
func (c *Client) CreateFormTemplate(ctx context.Context, name string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	return out.ID, c.call(ctx, http.MethodPost, "/v1/forms/templates", map[string]string{"name": name}, nil, &out)
}

// FormTemplate reads a template and its versions, oldest first.
func (c *Client) FormTemplate(ctx context.Context, id string) (FormTemplate, []FormVersion, error) {
	var out struct {
		Template FormTemplate  `json:"template"`
		Versions []FormVersion `json:"versions"`
	}
	err := c.call(ctx, http.MethodGet, "/v1/forms/templates/"+url.PathEscape(id), nil, nil, &out)
	return out.Template, out.Versions, err
}

// SaveFormDraft replaces a template's draft.
func (c *Client) SaveFormDraft(ctx context.Context, id string, d FormDefinition) error {
	return c.call(ctx, http.MethodPut, "/v1/forms/templates/"+url.PathEscape(id)+"/draft", d, nil, nil)
}

// PublishFormTemplate freezes the draft as the next version.
func (c *Client) PublishFormTemplate(ctx context.Context, id string) (FormVersion, error) {
	var out struct {
		Version FormVersion `json:"version"`
	}
	return out.Version, c.call(ctx, http.MethodPost, "/v1/forms/templates/"+url.PathEscape(id)+"/publish", nil, nil, &out)
}

// RetireFormTemplate stops new responses to a template.
func (c *Client) RetireFormTemplate(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/v1/forms/templates/"+url.PathEscape(id)+"/retire", nil, nil, nil)
}

// FormResponses lists one record's responses, newest first, without answers.
func (c *Client) FormResponses(ctx context.Context, ownerType, ownerID string) ([]FormResponse, error) {
	q := url.Values{"owner_type": {ownerType}, "owner_id": {ownerID}}
	var out struct {
		Responses []FormResponse `json:"responses"`
	}
	return out.Responses, c.call(ctx, http.MethodGet, "/v1/forms/responses?"+q.Encode(), nil, nil, &out)
}

// StartFormResponse starts a draft response to a version on a record;
// amends names the response it replaces, or "".
func (c *Client) StartFormResponse(ctx context.Context, versionID, ownerType, ownerID, amends string) (string, error) {
	in := map[string]string{"version_id": versionID, "owner_type": ownerType, "owner_id": ownerID}
	if amends != "" {
		in["amends"] = amends
	}
	var out struct {
		ID string `json:"id"`
	}
	return out.ID, c.call(ctx, http.MethodPost, "/v1/forms/responses", in, nil, &out)
}

// FormResponse reads a response with its answers, version and signature.
func (c *Client) FormResponse(ctx context.Context, id string) (FormFull, error) {
	var out FormFull
	return out, c.call(ctx, http.MethodGet, "/v1/forms/responses/"+url.PathEscape(id), nil, nil, &out)
}

// SaveFormAnswers replaces a draft's answers.
func (c *Client) SaveFormAnswers(ctx context.Context, id string, answers map[string]string) error {
	return c.call(ctx, http.MethodPut, "/v1/forms/responses/"+url.PathEscape(id)+"/answers",
		map[string]any{"answers": answers}, nil, nil)
}

// SubmitFormResponse makes a draft's saved answers final.
func (c *Client) SubmitFormResponse(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/v1/forms/responses/"+url.PathEscape(id)+"/submit", nil, nil, nil)
}

// FormSignTerms reads the signing terms as the server applies them now.
func (c *Client) FormSignTerms(ctx context.Context) (FormSignTerms, error) {
	var out FormSignTerms
	return out, c.call(ctx, http.MethodGet, "/v1/forms/sign-terms", nil, nil, &out)
}

// SignFormResponse signs a submitted response with a typed name, as the
// staff member (signerKind "staff") or for a person at the desk
// ("in_person").
func (c *Client) SignFormResponse(ctx context.Context, id, signerKind, typedName string, consent bool) (FormSignature, error) {
	in := map[string]any{"kind": "typed", "typed_name": typedName, "consent": consent, "signer_kind": signerKind}
	var out struct {
		Signature FormSignature `json:"signature"`
	}
	return out.Signature, c.call(ctx, http.MethodPost, "/v1/forms/responses/"+url.PathEscape(id)+"/sign", in, nil, &out)
}

// VerifyFormResponse rebuilds a signed response's hash and compares it.
func (c *Client) VerifyFormResponse(ctx context.Context, id string) (FormCheck, error) {
	var out FormCheck
	return out, c.call(ctx, http.MethodGet, "/v1/forms/responses/"+url.PathEscape(id)+"/verify", nil, nil, &out)
}

// MakeFormPDF makes the signed PDF of a signed response that has none.
func (c *Client) MakeFormPDF(ctx context.Context, id string) (FormSignature, error) {
	var out struct {
		Signature FormSignature `json:"signature"`
	}
	return out.Signature, c.call(ctx, http.MethodPost, "/v1/forms/responses/"+url.PathEscape(id)+"/pdf", nil, nil, &out)
}

// VoidFormResponse voids a response with one of the fixed reasons.
func (c *Client) VoidFormResponse(ctx context.Context, id, reason string) error {
	return c.call(ctx, http.MethodPost, "/v1/forms/responses/"+url.PathEscape(id)+"/void", map[string]string{"reason": reason}, nil, nil)
}

// MakeSignLink makes a single-use portal link for a customer to fill in and
// sign one of their responses. days zero is the business's default.
func (c *Client) MakeSignLink(ctx context.Context, customerID, responseID string, days int) (SignLink, error) {
	in := map[string]any{"purpose": FormSignPurpose, "subject_id": customerID, "ref_id": responseID}
	if days > 0 {
		in["lifetime_days"] = days
	}
	var out SignLink
	return out, c.call(ctx, http.MethodPost, "/v1/portal/links", in, nil, &out)
}

// SignLinks lists a customer's signing links, without tokens.
func (c *Client) SignLinks(ctx context.Context, customerID string) ([]SignLinkStatus, error) {
	var out []SignLinkStatus
	return out, c.call(ctx, http.MethodGet, "/v1/portal/subjects/"+url.PathEscape(customerID)+"/links?purpose="+FormSignPurpose,
		nil, nil, &out)
}
