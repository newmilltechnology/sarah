package documents

import (
	"context"
	"errors"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Owner is one kind of record documents are filed under, registered by the
// module that owns those records. Every field is required.
type Owner struct {
	// Type is "customer" for a base module, or module-prefixed:
	// "tasks.item".
	Type string
	// Module is the name of the module that registers the owner, such as
	// "tasks". Only that module's system job may erase the owner's
	// documents with EraseOwned.
	Module string
	// Class is the data class of documents on this owner: P0 to P2. P3
	// records (psychotherapy notes) take no documents.
	Class phiguard.Class
	// Exists reports whether ownerID is a live record of this type in the
	// tenant: nil, or any error for "no".
	Exists func(ctx context.Context, tenantID, ownerID string) error
	// MayRead and MayWrite are the owning module's own rule on that record
	// for a staff actor: nil allows, any error refuses.
	MayRead  func(ctx context.Context, a authz.Actor, ownerID string) error
	MayWrite func(ctx context.Context, a authz.Actor, ownerID string) error
}

// Errors AddOwner returns.
var (
	ErrBadOwner       = errors.New("documents: owner is malformed")
	ErrDuplicateOwner = errors.New("documents: owner type already registered")
	ErrFrozen         = errors.New("documents: owners are fixed once the server runs")
)

// Registry holds the owner types of a build. Modules add theirs in their
// Data hook; the documents module freezes it in its Jobs hook, once every
// Data hook has run.
type Registry struct {
	mu     sync.RWMutex
	owners map[string]Owner
	frozen bool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{owners: map[string]Owner{}} }

// AddOwner registers o. A malformed owner, a duplicate type or a frozen
// registry is an error, which fails start-up.
func (r *Registry) AddOwner(o Owner) error {
	if !ValidOwnerType(o.Type) || !moduleRE.MatchString(o.Module) || o.Class < phiguard.P0 || o.Class > phiguard.P2 ||
		o.Exists == nil || o.MayRead == nil || o.MayWrite == nil {
		return ErrBadOwner
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return ErrFrozen
	}
	if _, dup := r.owners[o.Type]; dup {
		return ErrDuplicateOwner
	}
	r.owners[o.Type] = o
	return nil
}

// Freeze stops further AddOwner calls.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// Owner returns the registered owner of type typ.
func (r *Registry) Owner(typ string) (Owner, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.owners[typ]
	return o, ok
}
