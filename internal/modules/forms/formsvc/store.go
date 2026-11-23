package formsvc

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/forms"
)

// Store keeps templates, versions, responses and signatures. Every write
// saves its audit events with the change, in one transaction. Answers and
// marks reach it sealed. Not-found is forms.ErrNotFound; a write against a
// record in the wrong state is forms.ErrConflict.
type Store interface {
	CreateTemplate(ctx context.Context, t forms.Template, events []audit.Event) error
	Templates(ctx context.Context, tenantID string) ([]forms.Template, error)
	Template(ctx context.Context, tenantID, id string) (forms.Template, error)
	// SaveDraft replaces an active template's draft.
	SaveDraft(ctx context.Context, tenantID, id string, d forms.Definition, by string, at time.Time, events []audit.Event) error
	// Publish freezes the active template's draft as the next version and
	// clears the draft. v carries everything but Version, which the store
	// sets; it returns the saved version.
	Publish(ctx context.Context, v forms.Version, events []audit.Event) (forms.Version, error)
	// Retire marks an active template retired.
	Retire(ctx context.Context, tenantID, id string, events []audit.Event) error
	Versions(ctx context.Context, tenantID, templateID string) ([]forms.Version, error)
	Version(ctx context.Context, tenantID, id string) (forms.Version, error)

	CreateResponse(ctx context.Context, r forms.Response, events []audit.Event) error
	// Response returns the response and its sealed answers (nil when none).
	Response(ctx context.Context, tenantID, id string) (forms.Response, []byte, error)
	// Responses lists one owner's responses, newest first, without answers.
	Responses(ctx context.Context, tenantID, ownerType, ownerID string) ([]forms.Response, error)
	// SaveAnswers replaces a draft's sealed answers.
	SaveAnswers(ctx context.Context, tenantID, id string, sealed []byte, events []audit.Event) error
	// Submit moves a draft to submitted with its final sealed answers.
	Submit(ctx context.Context, tenantID, id string, sealed []byte, at time.Time, events []audit.Event) error
	// Sign moves a submitted response to signed and saves its signature.
	Sign(ctx context.Context, s forms.Signature, markSealed []byte, events []audit.Event) error
	// Signature returns a response's signature and its sealed mark.
	Signature(ctx context.Context, tenantID, responseID string) (forms.Signature, []byte, error)
	// SetPDF fills in a signature's stored PDF, once.
	SetPDF(ctx context.Context, tenantID, signatureID, documentID, sha256 string, events []audit.Event) error
	// Void voids a response that is not already void.
	Void(ctx context.Context, tenantID, id, by, reason string, at time.Time, events []audit.Event) error
	// SignInTx signs through a portal link, on tx: the portal's transaction,
	// with the tenant already set, that also marks the link used (nil over
	// the memory store). When in.AnswersSealed is set it first moves the
	// draft to submitted with those answers. It writes only this module's
	// tables, and in.Events with them.
	SignInTx(ctx context.Context, tx pgx.Tx, in LinkSign) error
}

// LinkSign is one signing through a portal link: the signature and its
// sealed mark, and, when the response was still a draft, its final sealed
// answers and when they were submitted.
type LinkSign struct {
	Signature     forms.Signature
	MarkSealed    []byte
	AnswersSealed []byte    // nil when the response was already submitted
	SubmittedAt   time.Time // zero when the response was already submitted
	Events        []audit.Event
}
