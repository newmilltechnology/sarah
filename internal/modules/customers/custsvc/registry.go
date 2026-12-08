package custsvc

import (
	"errors"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
)

// ServiceRegistry is the name the customers module publishes its Registry
// under, for a layer's Data hook to reach.
const ServiceRegistry = "customers.registry"

// Errors the Registry returns. Each fails start-up.
var (
	// ErrRegistryFrozen means a layer called the Registry after the
	// customers module's Jobs hook froze it.
	ErrRegistryFrozen = errors.New("custsvc: customers registry is frozen")
	// ErrWordsSet means SetWords was called a second time.
	ErrWordsSet = errors.New("custsvc: customer words are already set")
	// ErrBadRegistration means a registration was empty or malformed.
	ErrBadRegistration = errors.New("custsvc: bad registration")
)

// DefaultWords are the words when no layer sets its own.
var DefaultWords = custapi.Words{One: "customer", Many: "customers", Former: "Former customer", InactiveLabel: "Inactive"}

// Registry is what layers add to the customers base in their Data hooks:
// what a customer is called, eligibility rules, a ban on erasing, extra
// permission grants, the assignment rule for grants that need one, and the
// notice purposes NoticeAddress serves. The customers module's Jobs hook
// freezes it (that hook runs after every Data hook); every call after that
// returns ErrRegistryFrozen. Safe for concurrent use.
type Registry struct {
	mu          sync.RWMutex
	frozen      bool
	words       *custapi.Words
	eligibility []namedEligibility
	forbidErase []string
	grants      []custperm.Grant
	perms       *custperm.Set
	assignment  func(tenantID, userID, customerID string) bool
	purposes    map[string]bool
}

type namedEligibility struct {
	name string
	fn   custapi.Eligibility
}

// NewRegistry returns an empty Registry: default words, the base grants,
// no assignment rule, no eligibility rule, no notice purpose.
func NewRegistry() *Registry {
	return &Registry{perms: custperm.NewSet(custperm.Base()), purposes: map[string]bool{}}
}

func (r *Registry) open() error {
	if r.frozen {
		return ErrRegistryFrozen
	}
	return nil
}

// SetWords sets what a customer is called. Once only: a second call returns
// ErrWordsSet. Every word must be set.
func (r *Registry) SetWords(w custapi.Words) error {
	if w.One == "" || w.Many == "" || w.Former == "" || w.InactiveLabel == "" {
		return ErrBadRegistration
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	if r.words != nil {
		return ErrWordsSet
	}
	r.words = &w
	return nil
}

// AddEligibility adds a rule Directory.Active applies to every customer.
func (r *Registry) AddEligibility(name string, fn custapi.Eligibility) error {
	if name == "" || fn == nil {
		return ErrBadRegistration
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	for _, e := range r.eligibility {
		if e.name == name {
			return ErrBadRegistration
		}
	}
	r.eligibility = append(r.eligibility, namedEligibility{name: name, fn: fn})
	return nil
}

// ForbidErase makes Erase refuse every customer, for reason (kept for the
// record, never shown to a caller).
func (r *Registry) ForbidErase(reason string) error {
	if reason == "" {
		return ErrBadRegistration
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	r.forbidErase = append(r.forbidErase, reason)
	return nil
}

// AddPermissions adds a layer's grants to the base table.
func (r *Registry) AddPermissions(grants []custperm.Grant) error {
	if len(grants) == 0 {
		return ErrBadRegistration
	}
	for _, g := range grants {
		if g.Role == "" || g.Group == "" || g.Action == "" {
			return ErrBadRegistration
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	r.grants = append(r.grants, grants...)
	r.perms = custperm.NewSet(custperm.Base(), r.grants)
	return nil
}

// SetAssignment sets the rule a grant that needs assignment asks: whether
// userID is assigned to customerID in tenantID. Once only. With none set, no
// such grant holds.
func (r *Registry) SetAssignment(fn func(tenantID, userID, customerID string) bool) error {
	if fn == nil {
		return ErrBadRegistration
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	if r.assignment != nil {
		return ErrBadRegistration
	}
	r.assignment = fn
	return nil
}

// AddNoticePurpose registers a purpose NoticeAddress serves.
func (r *Registry) AddNoticePurpose(name string) error {
	if name == "" {
		return ErrBadRegistration
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return err
	}
	if r.purposes[name] {
		return ErrBadRegistration
	}
	r.purposes[name] = true
	return nil
}

// Freeze closes the Registry; later calls return ErrRegistryFrozen.
func (r *Registry) Freeze() {
	r.mu.Lock()
	r.frozen = true
	r.mu.Unlock()
}

// Words returns the layer's words, or DefaultWords when none were set.
func (r *Registry) Words() custapi.Words {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.words == nil {
		return DefaultWords
	}
	return *r.words
}

// Allowed reports whether actor may take action on group of customerID
// under the base grants and every layer's, asking the assignment rule only
// for a grant that needs it.
func (r *Registry) Allowed(actor authz.Actor, tenantID, customerID string, group custperm.Group, action custperm.Action) bool {
	r.mu.RLock()
	perms, assign := r.perms, r.assignment
	r.mu.RUnlock()
	var assigned func() bool
	if assign != nil && customerID != "" {
		assigned = func() bool { return assign(tenantID, actor.UserID, customerID) }
	}
	return perms.Allowed(actor.Role, assigned, group, action)
}

func (r *Registry) eraseForbidden() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.forbidErase) > 0
}

func (r *Registry) noticePurpose(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.purposes[name]
}

func (r *Registry) eligibilities() []custapi.Eligibility {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]custapi.Eligibility, 0, len(r.eligibility))
	for _, e := range r.eligibility {
		out = append(out, e.fn)
	}
	return out
}

// MayWriteContact reports whether role may create customers and change
// their contact details on any record: a contact write grant that needs no
// assignment. The window offers New and Save on it (/v1/me).
func (r *Registry) MayWriteContact(role authz.Role) bool {
	return r.Allowed(authz.Actor{Role: role}, "", "", custperm.GroupContact, custperm.ActionWrite)
}

// WordMap is Words as the map /v1/me carries: one, many, former, inactive.
func (r *Registry) WordMap() map[string]string {
	w := r.Words()
	return map[string]string{"one": w.One, "many": w.Many, "former": w.Former, "inactive": w.InactiveLabel}
}
