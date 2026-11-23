// Package forms is the forms module, a neutral base module: form templates
// built from fields, published as frozen versions, responses to a version
// attached to any record of any module (an owner), and an electronic
// signature on a response.
//
// The module knows no record types and no industry words. A response's owner
// is a type string and an id, looked up in the documents module's owner
// registry, so a module registers an owner once for documents and forms.
//
// Whether a signature made here meets the US ESIGN Act or a state's UETA is
// not known (Nicky's lane, 2026-11-23: a legal question for counsel).
// Nothing in this module, its settings or its pages may say that it does.
//
// Answers, typed names and drawn strokes are client data: they are stored
// sealed with the field key (internal/fieldcrypt), and never reach a log, an
// audit row or an error. String, GoString and LogValue show ids only.
package forms

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"newmill-platform/internal/phiguard"
)

// Template statuses.
const (
	TemplateActive  = "active"
	TemplateRetired = "retired"
)

// Response statuses.
const (
	StatusDraft     = "draft"
	StatusSubmitted = "submitted"
	StatusSigned    = "signed"
	StatusVoided    = "voided"
)

// Void reasons: a fixed list, so no free text about a person is stored.
const (
	VoidEnteredInError = "entered_in_error"
	VoidWrongOwner     = "wrong_owner"
	VoidWithdrawn      = "withdrawn"
)

// ValidVoidReason reports whether r is one of the void reasons.
func ValidVoidReason(r string) bool {
	switch r {
	case VoidEnteredInError, VoidWrongOwner, VoidWithdrawn:
		return true
	}
	return false
}

// Store errors. Their text never carries an id, a value or an answer.
var (
	ErrInvalid  = errors.New("forms: invalid input")
	ErrNotFound = errors.New("forms: not found")
	ErrConflict = errors.New("forms: the record changed or is in the wrong state")
)

// Errors a caller of the service sees: codes only.
var (
	ErrForbidden  error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrBadRequest error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrMissing    error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInternal   error = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Template is a named form with at most one draft and any number of
// published versions.
type Template struct {
	ID        string
	TenantID  string
	Name      string
	Status    string
	Draft     *Definition // nil when there is no draft
	DraftBy   string
	DraftAt   *time.Time
	CreatedBy string
	CreatedAt time.Time
	Synthetic bool
}

// String shows ids only.
func (t Template) String() string {
	return fmt.Sprintf("Template{ID:%s, TenantID:%s}", t.ID, t.TenantID)
}

// LogValue shows ids only.
func (t Template) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", t.ID), slog.String("tenant_id", t.TenantID))
}

// Version is a published, frozen definition of a template. It never changes.
type Version struct {
	ID               string
	TenantID         string
	TemplateID       string
	TemplateName     string
	Version          int
	Definition       Definition
	DefinitionSHA256 string
	PublishedBy      string
	PublishedAt      time.Time
}

// String shows ids only.
func (v Version) String() string { return fmt.Sprintf("Version{ID:%s, TenantID:%s}", v.ID, v.TenantID) }

// LogValue shows ids only.
func (v Version) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", v.ID), slog.String("tenant_id", v.TenantID))
}

// Response is one owner's answers to one published version. Answers travel
// separately, sealed in the store and opened only for a caller who may read.
type Response struct {
	ID           string
	TenantID     string
	TemplateID   string
	TemplateName string
	VersionID    string
	Version      int
	OwnerType    string
	OwnerID      string
	Class        phiguard.Class
	Status       string
	Amends       string // the response this one corrects, or ""
	AmendedBy    string // the newest response that corrects this one, or ""
	CreatedBy    string
	CreatedAt    time.Time
	SubmittedAt  *time.Time
	SignedAt     *time.Time
	VoidedBy     string
	VoidedAt     *time.Time
	VoidReason   string
	Synthetic    bool
}

// String shows ids only.
func (r Response) String() string {
	return fmt.Sprintf("Response{ID:%s, TenantID:%s}", r.ID, r.TenantID)
}

// GoString shows ids only.
func (r Response) GoString() string {
	return fmt.Sprintf("forms.Response{ID:%q, TenantID:%q}", r.ID, r.TenantID)
}

// LogValue shows ids only.
func (r Response) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", r.ID), slog.String("tenant_id", r.TenantID))
}

// micro is t in UTC, cut to whole microseconds, as PostgreSQL keeps it.
func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// Micro is micro for the module's other packages.
func Micro(t time.Time) time.Time { return micro(t) }
