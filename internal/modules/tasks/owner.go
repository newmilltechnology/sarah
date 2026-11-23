package tasks

import (
	"context"
	"errors"
	"sort"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

// Place is what an assignee sees of an item's owner: a label and where the
// work is. Never a person's name or contact details.
type Place struct {
	Label      string
	Street     string
	City       string
	Region     string
	PostalCode string
}

// Owner is one kind of record work items attach to, registered by the
// module that owns those records. Exists, MayRead and MayWrite are
// required; the rest are optional.
type Owner struct {
	// Type is "customer" for a base module, or module-prefixed:
	// "property.unit".
	Type string
	// Class is the data class of items on this owner: P0 to P2. P3 records
	// (psychotherapy notes) take no work items.
	Class phiguard.Class
	// Categories are the category values items on this owner may carry; an
	// owner with none takes items with no category only.
	Categories []string
	// Approval makes a new item that is not an emergency start pending,
	// until an administrator approves or declines it.
	Approval bool
	// Exists reports whether ownerID is a live record of this type in the
	// tenant: nil, or any error for "no".
	Exists func(ctx context.Context, tenantID, ownerID string) error
	// MayRead and MayWrite are the owning module's own rule on that record
	// for a staff actor: nil allows.
	MayRead  func(ctx context.Context, a authz.Actor, ownerID string) error
	MayWrite func(ctx context.Context, a authz.Actor, ownerID string) error
	// ClientRef, when set, names the person the record is about, for the
	// core decision's care-team rule.
	ClientRef func(ctx context.Context, tenantID, ownerID string) string
	// Place is what an assignee sees of the owner; nil shows nothing.
	Place func(ctx context.Context, tenantID, ownerID string) (Place, error)
	// Changed is called after a committed status change, with the status it
	// left. It runs in the request and must not block for long.
	Changed func(ctx context.Context, it Item, from Status)
}

// HasCategory reports whether c is allowed on o: "" always, otherwise one
// of its categories.
func (o Owner) HasCategory(c string) bool {
	if c == "" {
		return true
	}
	for _, x := range o.Categories {
		if x == c {
			return true
		}
	}
	return false
}

// Errors AddOwner returns.
var (
	ErrBadOwner       = errors.New("tasks: owner is malformed")
	ErrDuplicateOwner = errors.New("tasks: owner type already registered")
	ErrFrozen         = errors.New("tasks: owners are fixed once the server runs")
)

// Registry holds the owner types of a build. Modules add theirs in their
// Data hook; the tasks module freezes it in its Jobs hook, once every Data
// hook has run.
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
	if !ValidOwnerType(o.Type) || o.Class < phiguard.P0 || o.Class > phiguard.P2 || o.Exists == nil || o.MayRead == nil || o.MayWrite == nil {
		return ErrBadOwner
	}
	seen := map[string]bool{}
	for _, c := range o.Categories {
		if !ValidCategory(c) || seen[c] {
			return ErrBadOwner
		}
		seen[c] = true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return ErrFrozen
	}
	if _, dup := r.owners[o.Type]; dup {
		return ErrDuplicateOwner
	}
	o.Categories = append([]string(nil), o.Categories...)
	r.owners[o.Type] = o
	return nil
}

// Freeze stops further AddOwner calls.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// Owner returns the registered owner of type t.
func (r *Registry) Owner(t string) (Owner, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.owners[t]
	return o, ok
}

// Categories is every registered category, sorted: a vendor's trade is one
// of them.
func (r *Registry) Categories() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for _, o := range r.owners {
		for _, c := range o.Categories {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	sort.Strings(out)
	return out
}
