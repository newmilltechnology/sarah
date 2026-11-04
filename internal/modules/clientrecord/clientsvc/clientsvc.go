// Package clientsvc is the real clientapi.Reader of the Client Record module.
//
// A Service reads client records from a Store, checks every read against the
// core's authorization layer (internal/authz) under the tenant's switches and
// the module's declared contact-read permission
// (internal/modules/clientrecord/clientperm), and writes the read to the core's
// audit chain (internal/audit). Access is denied by default: an actor may see a
// client only when the core decision allows the read and the declared table
// grants it, and every read, allowed or refused, is audited as the core sees it.
//
// There is no database and no network here. A Store abstracts storage, a
// Policies source supplies each tenant's switches and care-team source, and the
// audit chain is the core's own Writer. Synthetic data only, per the project's
// Synthetic-Data Rule v1: the test MemoryStore refuses any client that does not
// carry Synthetic true.
//
// Denied and not-found are indistinguishable to a caller: a client the actor
// may not see and a client that is not there both return clientapi.ErrNotFound,
// and the core decision always runs before the Store is read so a denied client
// is never loaded. The audit chain records the difference the caller cannot
// see, as ids only: never a name, never contact detail, never a field value.
package clientsvc

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientperm"
	"newmill-platform/internal/phiguard"
)

// _ asserts at compile time that *Service is a clientapi.Reader.
var _ clientapi.Reader = (*Service)(nil)

// The fixed audit fields every event this package writes carries. They are
// coarse labels and ids only: never a name and never a field value.
const (
	auditAction     = "client_record.read"
	auditObjectType = "client_record"
	auditSource     = "clientsvc"
)

// outcome is the audit outcome of one call. It is one of the three strings the
// audit chain accepts, chosen by the mechanism that ended the call rather than
// by the error returned, so that a denial and a not-found that return the same
// clientapi.ErrNotFound still differ in the audit log.
type outcome string

const (
	outcomeAllowed  outcome = "allowed"
	outcomeDenied   outcome = "denied"
	outcomeNotFound outcome = "not_found"
)

var (
	// ErrMissingDependency means New was given a nil Store, Policies or Writer.
	ErrMissingDependency = errors.New("clientsvc: missing dependency")
	// ErrNotSynthetic means a client without Synthetic true was offered to a
	// MemoryStore, which the Synthetic-Data Rule v1 forbids.
	ErrNotSynthetic = errors.New("clientsvc: client must carry Synthetic true")
)

// Store reads client records. Get returns the client with the given ids and
// whether it was found, or an error when the read itself failed. Implementations
// must be safe for concurrent use.
type Store interface {
	Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error)
}

// Policies is where the service gets a tenant's switches and care-team source,
// as an authz.Policy for the core decision to apply.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// storeKey indexes a MemoryStore by tenant and client.
type storeKey struct {
	tenantID string
	clientID string
}

// MemoryStore is an in-memory Store for tests. It is safe for concurrent use
// and stores a private copy of every client, so callers cannot reach its
// records through the values they pass in or get back.
type MemoryStore struct {
	mu    sync.RWMutex
	items map[storeKey]clientrecord.Client
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: make(map[storeKey]clientrecord.Client)}
}

// Put stores c, replacing any client already stored under the same tenant and
// id. Per the Synthetic-Data Rule v1 it refuses a client that does not carry
// Synthetic true, returning ErrNotSynthetic and storing nothing.
func (m *MemoryStore) Put(c clientrecord.Client) error {
	if !c.Synthetic {
		return ErrNotSynthetic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = make(map[storeKey]clientrecord.Client)
	}
	m.items[storeKey{tenantID: c.TenantID, clientID: c.ID}] = cloneClient(c)
	return nil
}

// Get implements Store. It returns a private copy so the caller cannot mutate
// what the store holds.
func (m *MemoryStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.items[storeKey{tenantID: tenantID, clientID: clientID}]
	if !ok {
		return clientrecord.Client{}, false, nil
	}
	return cloneClient(c), true, nil
}

// cloneClient returns a copy of c that shares no slice or pointer with it, so a
// record handed to or from a MemoryStore cannot be changed through the original.
func cloneClient(c clientrecord.Client) clientrecord.Client {
	if c.ContactPrefs.Channels != nil {
		ch := make([]clientapi.Channel, len(c.ContactPrefs.Channels))
		copy(ch, c.ContactPrefs.Channels)
		c.ContactPrefs.Channels = ch
	}
	if c.ArchivedAt != nil {
		at := *c.ArchivedAt
		c.ArchivedAt = &at
	}
	return c
}

// Service reads client records behind the core's authorization and audit. It is
// safe for concurrent use once built: it holds no mutable state of its own, and
// its Store, Policies and audit Writer are each responsible for their own
// concurrency.
type Service struct {
	store    Store
	policies Policies
	writer   *audit.Writer
}

// New returns a Service over store, policies and writer. Every one must be set;
// New returns ErrMissingDependency wrapped with the name of the missing field
// when one is nil.
func New(store Store, policies Policies, writer *audit.Writer) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("clientsvc: New: %w: store", ErrMissingDependency)
	}
	if policies == nil {
		return nil, fmt.Errorf("clientsvc: New: %w: policies", ErrMissingDependency)
	}
	if writer == nil {
		return nil, fmt.Errorf("clientsvc: New: %w: writer", ErrMissingDependency)
	}
	return &Service{store: store, policies: policies, writer: writer}, nil
}

// check runs the single authorization path every method shares and, only when
// access is allowed, reads the record. In order it: guards the tenant, gets the
// Policy, applies the core decision, applies the declared contact-read
// permission, and then reads the Store. It returns the record (meaningful only
// when oc is outcomeAllowed), the resolved Policy (meaningful once the Policy
// was reached, for IsOnCareTeam), the audit outcome, whether an audit event is
// owed, and a non-nil error when a dependency failed. The decision always runs
// before the Store, so a client the actor may not see is never loaded.
func (s *Service) check(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (clientrecord.Client, authz.Policy, outcome, bool, error) {
	// (a) Tenant guard, before the Policy or the Store. A caller whose tenant is
	// missing or differs from the actor's own is answered not found without
	// probing another tenant's policy or records.
	if tenantID == "" || tenantID != actor.TenantID {
		return clientrecord.Client{}, authz.Policy{}, outcomeNotFound, true, nil
	}
	// (b) The tenant's switches and care-team source.
	policy, err := s.policies.Policy(ctx, tenantID)
	if err != nil {
		return clientrecord.Client{}, authz.Policy{}, "", false, err
	}
	// (c) The core decision for a P1 read of this client record.
	obj := authz.Object{TenantID: tenantID, Type: auditObjectType, ID: clientID, ClientRef: clientID}
	d := policy.Decide(actor, authz.ActionRead, obj, phiguard.P1)
	// (d) The module's declared permission to read the contact group, which the
	// core decision alone does not cover: a clinician off the care team is
	// refused even when min_necessary at Lower would let the core read pass.
	onTeam := policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, actor.UserID, clientID)
	if !d.Allowed || !clientperm.Allowed(actor.Role, onTeam, clientperm.GroupContact, clientperm.ActionRead) {
		return clientrecord.Client{}, policy, outcomeDenied, true, nil
	}
	// (e) Only now read the Store. A missing client is not found.
	c, found, err := s.store.Get(ctx, tenantID, clientID)
	if err != nil {
		return clientrecord.Client{}, policy, "", false, err
	}
	if !found {
		return clientrecord.Client{}, policy, outcomeNotFound, d.Audit, nil
	}
	return c, policy, outcomeAllowed, d.Audit, nil
}

// record writes the one audit event this call owes and returns a fail-closed
// error carrying the internal code when the write fails.
func (s *Service) record(ctx context.Context, tenantID, actorUserID, clientID string, oc outcome) error {
	e := audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      auditAction,
		ObjectType:  auditObjectType,
		ObjectID:    clientID,
		Outcome:     string(oc),
		Source:      auditSource,
	}
	if err := s.writer.Record(ctx, e); err != nil {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return nil
}

// resolve is the shared body of every method: it runs check, writes the audit
// event when one is owed, and turns the outcome into either a record to show or
// the caller-facing error. A denial and a missing client both yield
// clientapi.ErrNotFound, so a caller cannot tell them apart. It fails closed:
// when the audit write fails or a dependency errors, it returns an error and no
// data, and the caller never sees a record.
func (s *Service) resolve(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (clientrecord.Client, authz.Policy, error) {
	c, policy, oc, auditNow, err := s.check(ctx, tenantID, actor, clientID)
	if err != nil {
		return clientrecord.Client{}, authz.Policy{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if auditNow {
		if aerr := s.record(ctx, tenantID, actor.UserID, clientID, oc); aerr != nil {
			return clientrecord.Client{}, authz.Policy{}, aerr
		}
	}
	switch oc {
	case outcomeAllowed:
		return c, policy, nil
	default:
		return clientrecord.Client{}, authz.Policy{}, clientapi.ErrNotFound
	}
}

// GetClientSummary returns the summary of clientID in tenantID: its id, a display
// name (the preferred name when set, else the legal name) and its status.
func (s *Service) GetClientSummary(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (clientapi.ClientSummary, error) {
	c, _, err := s.resolve(ctx, tenantID, actor, clientID)
	if err != nil {
		return clientapi.ClientSummary{}, err
	}
	name := c.LegalName
	if c.PreferredName != "" {
		name = c.PreferredName
	}
	return clientapi.ClientSummary{ID: c.ID, DisplayName: name, Status: c.Status}, nil
}

// ReminderChannels returns a copy of the channels clientID accepts reminders on.
// The result holds channel kinds only, never an address or number, and is empty
// when the client has no reminders. Changing the result does not change the
// store.
func (s *Service) ReminderChannels(ctx context.Context, tenantID string, actor authz.Actor, clientID string) ([]clientapi.Channel, error) {
	c, _, err := s.resolve(ctx, tenantID, actor, clientID)
	if err != nil {
		return nil, err
	}
	out := make([]clientapi.Channel, len(c.ContactPrefs.Channels))
	copy(out, c.ContactPrefs.Channels)
	return out, nil
}

// IsOnCareTeam reports whether clinicianID is on the care team of clientID. It
// first runs the same check as every other read for clientID, so an actor who
// may not see the client cannot use it to probe the care team, then answers from
// the tenant's care-team source.
func (s *Service) IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, clientID string) (bool, error) {
	_, policy, err := s.resolve(ctx, tenantID, actor, clientID)
	if err != nil {
		return false, err
	}
	return policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, clinicianID, clientID), nil
}
