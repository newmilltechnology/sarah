// Package portal is the portal module: the part a business's customers use
// from home, through single-use links and booking requests, never through
// accounts.
//
// It holds four things, each with a memory store here and a PostgreSQL store
// in portalpg. Links and booking requests are the neutral base; forms and
// submissions are intake: plan v2 moves them to the clinical layer, so their
// clinic wording is left as is and marked "Clinical layer (plan v2)".
//
//   - Links: a single-use link for one subject and one registered purpose
//     ("<module>.<name>", see Purposes; the portal registers portal.intake
//     itself for now). The token is 32 bytes from crypto/rand, base64url
//     without padding, handed to the caller once; only its SHA-256 hash is
//     stored. A link expires, is used once (Complete, all or nothing), locks
//     after a number of wrong birth-date answers when its verifier asks for
//     one, and can be revoked.
//   - Forms: a clinic's intake form definitions, by name and version, with
//     ordered fields; Validate checks a submission's answers against one.
//   - Submissions: a client's answers to a form, sealed with the field key
//     (internal/fieldcrypt) as one blob. Submitting uses the link; one
//     submission per link.
//   - Booking requests: a requester's ask for a slot, name and contact sealed;
//     staff confirm or decline. Nothing is booked here.
//
// Service puts the audit chain and the deny-by-default staff gate in front
// of the store. Errors it returns to callers are phiguard codes, never data;
// every way a link can fail returns the same error, while the audit chain
// records the real reason.
//
// Nothing in this package prints or logs a token, a hash, an answer, a name
// or a contact: String, GoString and LogValue show ids only.
package portal

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"newmill-platform/internal/phiguard"
)

// PurposeIntake is the intake purpose's registered key: a client fills in
// an intake form. The portal registers it itself for now; the clinical layer
// takes it later (plan v2).
const PurposeIntake = "portal.intake"

// Link verifiers: what a person proves before a link's pages open. A link
// copies its purpose's verifier when it is made.
const (
	// VerifyNone opens the link on its token alone. A purpose that shows
	// anything above P0 may not use it.
	VerifyNone = "none"
	// VerifyBirthDate asks for the date of birth on file for the link's
	// subject, honouring portal.birthdate_check; wrong tries lock the link.
	VerifyBirthDate = "birth_date"
)

// ValidVerify reports a known verifier.
func ValidVerify(v string) bool { return v == VerifyNone || v == VerifyBirthDate }

// MaxLinkLifetime is the longest lifetime a link may be given, the top of
// portal.link_lifetime_days.
const MaxLinkLifetime = 30 * 24 * time.Hour

// Booking request statuses.
const (
	StatusPending   = "pending"
	StatusConfirmed = "confirmed"
	StatusDeclined  = "declined"
)

// Store errors. Their text never carries an id, a value or a token.
var (
	ErrInvalid       = errors.New("portal: invalid input")
	ErrNotFound      = errors.New("portal: not found")
	ErrDuplicate     = errors.New("portal: duplicate")
	ErrLinkUnusable  = errors.New("portal: link is used, locked, revoked or expired")
	ErrBadTransition = errors.New("portal: booking request status change not allowed")
)

// Errors a caller of Service sees: codes only.
var (
	// ErrLinkRefused is returned for every way a link can fail, from a
	// malformed or unknown token to a wrong birth date, so a caller learns
	// nothing about which. The audit chain records the reason.
	ErrLinkRefused = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	// ErrForbidden is returned when the staff gate refuses the actor.
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrBadRequest is returned for input that fails validation.
	ErrBadRequest = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	// ErrMissing is returned to staff for a record that is not in their
	// clinic.
	ErrMissing = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	// ErrInternal is returned when a store or the audit chain fails.
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
	// ErrConflict is returned when the world changed under a request, such
	// as a slot taken since it was offered. Its code is invalid; the staff
	// API answers it with 409.
	ErrConflict = &phiguard.ClientError{Code: phiguard.ErrInvalid}
)

// Link is one single-use link for one subject and one registered purpose.
// TokenHash is the SHA-256 of the token's 32 random bytes; the token itself
// is never stored. SubjectID is who the link is for (for intake, the
// client); RefID is what it is about, a uuid or "" (for intake, the form);
// Verify is the purpose's verifier, copied when the link is made.
type Link struct {
	ID           string
	TenantID     string
	SubjectID    string
	RefID        string
	Purpose      string
	Verify       string
	TokenHash    []byte `json:"-"`
	CreatedBy    string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	UsedAt       *time.Time
	FailedChecks int
	LockedAt     *time.Time
	RevokedAt    *time.Time
	Synthetic    bool
}

// String shows ids only.
func (l Link) String() string {
	return fmt.Sprintf("Link{ID:%s, TenantID:%s}", l.ID, l.TenantID)
}

// GoString shows ids only.
func (l Link) GoString() string {
	return fmt.Sprintf("portal.Link{ID:%q, TenantID:%q}", l.ID, l.TenantID)
}

// LogValue shows ids and the purpose (P0) only.
func (l Link) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", l.ID), slog.String("tenant_id", l.TenantID), slog.String("purpose", l.Purpose))
}

// Link check reasons, recorded as the audit outcome of a failed check.
const (
	ReasonOK             = "allowed"
	ReasonNotFound       = "not_found"
	ReasonExpired        = "expired"
	ReasonUsed           = "used"
	ReasonLocked         = "locked"
	ReasonRevoked        = "revoked"
	ReasonWrongBirthDate = "wrong_birth_date"
	ReasonNoBirthDate    = "no_birth_date"
	// ReasonPortalOff: the clinic has the portal (or self-booking) off.
	ReasonPortalOff = "portal_off"
	// ReasonCheckOff: the link opened without a date of birth because the
	// clinic has portal.birthdate_check off.
	ReasonCheckOff = "allowed_no_birth_date_check"
	// ReasonUnknownPurpose: the link's purpose is not registered in this
	// build.
	ReasonUnknownPurpose = "unknown_purpose"
)

// State reports why the link cannot be used at now, or ReasonOK. Revoked is
// reported before locked, locked before used, used before expired.
func (l Link) State(now time.Time) string {
	switch {
	case l.RevokedAt != nil:
		return ReasonRevoked
	case l.LockedAt != nil:
		return ReasonLocked
	case l.UsedAt != nil:
		return ReasonUsed
	case !now.Before(l.ExpiresAt):
		return ReasonExpired
	}
	return ReasonOK
}

// micro cuts t to UTC whole microseconds, as PostgreSQL keeps it.
func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// sameDate reports whether a and b fall on the same calendar date, each in
// its own location: a date of birth compares by year, month and day only.
func sameDate(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
