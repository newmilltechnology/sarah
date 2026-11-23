package portal

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/phiguard"
)

// A link purpose is what a link is for: "<module>.<name>", registered by
// the module that serves it (the portal registers portal.intake itself for
// now). The registry is published to the modules after the portal as
// "portal.purposes" (module.Get[*portal.Purposes]); each registers its own
// purposes in its Data hook, and the registry is frozen before the public
// listener serves.

// purposeKeyRE is a purpose key: the module part as a module name is, a dot,
// then the purpose's own name. Migration 8006 checks the same shape.
var purposeKeyRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}\.[a-z][a-z0-9_]{1,40}$`)

// ValidPurposeKey reports a well-formed purpose key, "<module>.<name>".
func ValidPurposeKey(k string) bool { return purposeKeyRE.MatchString(k) }

// Purpose is one registered link purpose.
type Purpose struct {
	// Key is "<module>.<name>", lower case; the module part names the
	// module that registers it.
	Key string
	// Label is the purpose's name as staff see it.
	Label string
	// Verify is what a person proves before the link opens: VerifyNone or
	// VerifyBirthDate. Each link copies it when it is made.
	Verify string
	// Shows is the highest class of data the purpose's pages show. Anything
	// above P0 needs a verifier.
	Shows phiguard.Class
	// MaxLifetime is the longest a link of this purpose may live; zero is
	// MaxLinkLifetime, the most any link may.
	MaxLifetime time.Duration
	// Authorize is the purpose's own decision on who may make, list (with
	// this purpose) and revoke its links for subjectID: roles, visibility,
	// care team, whatever its module holds. refID is "" when listing. The
	// portal asks it only after its own baseline (an actor not disabled,
	// MFA-verified, with uuid tenant and user ids). It returns nil to allow,
	// or ErrForbidden, ErrMissing or ErrBadRequest to refuse; any other
	// error refuses as internal.
	Authorize func(ctx context.Context, a authz.Actor, subjectID, refID string) error
	// CheckRef checks that the ref of a new link exists in the staff
	// member's tenant (and that subject and ref go together), after
	// Authorize allowed. Same returns as Authorize.
	CheckRef func(ctx context.Context, a authz.Actor, subjectID, refID string) error
	// Policy is what the purpose's pages may do in the browser. Its rate,
	// when set, is counted per purpose on top of the link pages' own.
	Policy portalweb.Policy
	// Serve answers a request on an open, verified link.
	Serve func(w http.ResponseWriter, r *http.Request, o Opened)
}

// Opened is a link as its purpose's Serve gets it: open and verified.
type Opened struct {
	// Link is a copy of the link, never its token or hash.
	Link Link
	// Session is the verifier's session id, "" for VerifyNone or when the
	// clinic has the birth-date check off.
	Session string
	// CSRF is the request's double-submit token; a form posts it as "csrf".
	CSRF string
	// Complete finishes the link, all or nothing: in one transaction with
	// the tenant set, it checks the link is still open, runs write, marks
	// the link used and audits portal_link.used, then commits. write runs
	// the purpose's own store methods on tx and writes only its own module's
	// tables. A link already used, or used meanwhile, is ErrLinkRefused and
	// write does not run; a failing write leaves the link open and its error
	// is returned. Over the memory store tx is nil.
	Complete func(ctx context.Context, write func(tx pgx.Tx) error) error
}

// Registry errors. Their text never carries a value.
var (
	ErrPurposeInvalid   = errors.New("portal: purpose is not well formed")
	ErrPurposeDuplicate = errors.New("portal: purpose already registered")
	ErrPurposesFrozen   = errors.New("portal: purposes are frozen")
)

// Purposes is the registry of link purposes. It is safe for concurrent use.
// Once frozen, nothing more registers.
type Purposes struct {
	mu     sync.RWMutex
	byKey  map[string]Purpose
	frozen bool
}

// NewPurposes returns an empty registry.
func NewPurposes() *Purposes { return &Purposes{byKey: map[string]Purpose{}} }

// Register adds p. It refuses a malformed key, a key already registered, a
// nil Authorize, CheckRef or Serve, a lifetime below zero or above
// MaxLinkLifetime, an unknown verifier, a purpose that shows P1 or above
// with VerifyNone, and anything once the registry is frozen.
func (ps *Purposes) Register(p Purpose) error {
	if ps == nil {
		return ErrPurposeInvalid
	}
	switch {
	case !ValidPurposeKey(p.Key), p.Authorize == nil, p.CheckRef == nil, p.Serve == nil,
		p.MaxLifetime < 0, p.MaxLifetime > MaxLinkLifetime, !ValidVerify(p.Verify),
		p.Shows < phiguard.P0 || p.Shows > phiguard.P3,
		p.Shows >= phiguard.P1 && p.Verify == VerifyNone:
		return ErrPurposeInvalid
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.frozen {
		return ErrPurposesFrozen
	}
	if ps.byKey == nil {
		ps.byKey = map[string]Purpose{}
	}
	if _, dup := ps.byKey[p.Key]; dup {
		return ErrPurposeDuplicate
	}
	if p.MaxLifetime == 0 {
		p.MaxLifetime = MaxLinkLifetime
	}
	ps.byKey[p.Key] = p
	return nil
}

// Lookup returns the purpose registered under key.
func (ps *Purposes) Lookup(key string) (Purpose, bool) {
	if ps == nil {
		return Purpose{}, false
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	p, ok := ps.byKey[key]
	return p, ok
}

// Keys returns the registered keys, sorted.
func (ps *Purposes) Keys() []string {
	if ps == nil {
		return nil
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	out := make([]string, 0, len(ps.byKey))
	for k := range ps.byKey {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Freeze closes the registry; Register fails from then on. Freezing twice
// is fine.
func (ps *Purposes) Freeze() {
	if ps == nil {
		return
	}
	ps.mu.Lock()
	ps.frozen = true
	ps.mu.Unlock()
}

// Frozen reports whether the registry is frozen.
func (ps *Purposes) Frozen() bool {
	if ps == nil {
		return true
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.frozen
}
