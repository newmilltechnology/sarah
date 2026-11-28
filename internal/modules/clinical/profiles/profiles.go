// Package profiles is the clinical profile of a customer: the clinical
// layer's own facts about a customer of the customers module. It holds one
// fact for now, the insurer sex: the sex as recorded with the insurer, for
// claims (837 DMG03: "M", "F" or "U"). It is not a gender identity and is
// never shown as one.
//
// Access is the clinical intake group's (customers registry): read for
// those who may read intake, set for those who may write it. Every call is
// audited, ids only. Synthetic data only: every profile carries Synthetic
// true.
package profiles

import (
	"context"
	"errors"
	"sync"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/phiguard"
)

// FieldInsurerSex is the phiguard name of the insurer sex.
const FieldInsurerSex = "clinical.insurer_sex"

// RegisterFields records the class of the profile's fields with phiguard:
// the insurer sex is clinical (P2).
func RegisterFields() { phiguard.Register(FieldInsurerSex, phiguard.P2) }

// The insurer sex values.
const (
	SexMale    = "M"
	SexFemale  = "F"
	SexUnknown = "U"
)

// ValidSex reports whether s is one of the three insurer sex values.
func ValidSex(s string) bool { return s == SexMale || s == SexFemale || s == SexUnknown }

// GroupIntake is the clinical intake group the profile shares its access with.
const GroupIntake custperm.Group = "intake"

// Audit labels.
const (
	AuditRead  = "clinical.profile.read"
	AuditWrite = "clinical.profile.write"
	ObjectType = "clinical.profile"
	source     = "profiles"
)

// Errors a caller sees: codes only.
var (
	ErrNotFound = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid  = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal = &phiguard.ClientError{Code: phiguard.ErrInternal}
)

// Profile is one customer's clinical profile.
type Profile struct {
	TenantID    string
	CustomerRef string
	InsurerSex  string
	Synthetic   bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Store keeps profiles per tenant. Get reports false for none.
type Store interface {
	Get(ctx context.Context, tenantID, customerRef string) (Profile, bool, error)
	Upsert(ctx context.Context, p Profile) error
}

// Customers confirms the actor may see a customer (custapi.Reader.Exists).
type Customers interface {
	Exists(ctx context.Context, tenantID string, actor authz.Actor, customerID string) error
}

// Allowed is the customers registry's permission check
// (custsvc.Registry.Allowed).
type Allowed func(actor authz.Actor, tenantID, customerID string, group custperm.Group, action custperm.Action) bool

// Service reads and sets clinical profiles.
type Service struct {
	store   Store
	clients Customers
	allowed Allowed
	writer  *audit.Writer
	clock   func() time.Time
}

// New returns a Service; every argument but clock (nil is time.Now) is
// required.
func New(store Store, clients Customers, allowed Allowed, writer *audit.Writer, clock func() time.Time) (*Service, error) {
	if store == nil || clients == nil || allowed == nil || writer == nil {
		return nil, errors.New("profiles: store, customers, permission check and audit writer are required")
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: store, clients: clients, allowed: allowed, writer: writer, clock: clock}, nil
}

func (s *Service) record(ctx context.Context, tenantID, actorID, action, customerID, outcome, src string) error {
	if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, ActorUserID: actorID, Action: action,
		ObjectType: ObjectType, ObjectID: customerID, Outcome: outcome, Source: src}); err != nil {
		return ErrInternal
	}
	return nil
}

// gate runs the checks every staff call starts with: a signed-in actor of
// the tenant, the intake permission for act, and the customers module's
// own check on the customer. A refusal is audited and is ErrNotFound.
func (s *Service) gate(ctx context.Context, tenantID string, a authz.Actor, customerID, action string, act custperm.Action) error {
	if !ids.IsUUID(a.TenantID) || a.TenantID != tenantID || a.Disabled || !a.MFAVerified || !ids.IsUUID(customerID) {
		if ids.IsUUID(a.TenantID) {
			_ = s.record(ctx, a.TenantID, a.UserID, action, customerID, "denied", source)
		}
		return ErrNotFound
	}
	if !s.allowed(a, tenantID, customerID, GroupIntake, act) || s.clients.Exists(ctx, tenantID, a, customerID) != nil {
		if err := s.record(ctx, tenantID, a.UserID, action, customerID, "denied", source); err != nil {
			return err
		}
		return ErrNotFound
	}
	return nil
}

// InsurerSex returns customerID's insurer sex, "" when none is on file.
func (s *Service) InsurerSex(ctx context.Context, tenantID string, a authz.Actor, customerID string) (string, error) {
	if err := s.gate(ctx, tenantID, a, customerID, AuditRead, custperm.ActionRead); err != nil {
		return "", err
	}
	p, ok, err := s.store.Get(ctx, tenantID, customerID)
	if err != nil {
		_ = s.record(ctx, tenantID, a.UserID, AuditRead, customerID, "error", source)
		return "", ErrInternal
	}
	if err := s.record(ctx, tenantID, a.UserID, AuditRead, customerID, "allowed", source); err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return p.InsurerSex, nil
}

// SetInsurerSex sets customerID's insurer sex to sex ("M", "F" or "U").
// The allowed write is audited first; if that cannot be written nothing is
// saved.
func (s *Service) SetInsurerSex(ctx context.Context, tenantID string, a authz.Actor, customerID, sex string) error {
	if err := s.gate(ctx, tenantID, a, customerID, AuditWrite, custperm.ActionWrite); err != nil {
		return err
	}
	if !ValidSex(sex) {
		_ = s.record(ctx, tenantID, a.UserID, AuditWrite, customerID, "denied", source)
		return ErrInvalid
	}
	if err := s.record(ctx, tenantID, a.UserID, AuditWrite, customerID, "allowed", source); err != nil {
		return err
	}
	now := s.clock().UTC().Truncate(time.Microsecond)
	if err := s.store.Upsert(ctx, Profile{TenantID: tenantID, CustomerRef: customerID, InsurerSex: sex,
		Synthetic: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		_ = s.record(ctx, tenantID, a.UserID, AuditWrite, customerID, "error", source)
		return ErrInternal
	}
	return nil
}

// InsurerSexForJob returns customerID's insurer sex to a system job (the
// claims build), "" when none is on file, audited with the job's Source.
func (s *Service) InsurerSexForJob(ctx context.Context, job authz.SystemJob, tenantID, customerID string) (string, error) {
	if job.Check() != nil || !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return "", ErrNotFound
	}
	p, ok, err := s.store.Get(ctx, tenantID, customerID)
	if err != nil {
		_ = s.record(ctx, tenantID, "", AuditRead, customerID, "error", job.Source())
		return "", ErrInternal
	}
	if err := s.record(ctx, tenantID, "", AuditRead, customerID, "allowed", job.Source()); err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return p.InsurerSex, nil
}

// MemoryStore is a Store in memory, for tests. It refuses a profile that is
// not synthetic.
type MemoryStore struct {
	mu sync.Mutex
	m  map[[2]string]Profile
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{m: map[[2]string]Profile{}} }

// Get implements Store.
func (m *MemoryStore) Get(_ context.Context, tenantID, customerRef string) (Profile, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.m[[2]string{tenantID, customerRef}]
	return p, ok, nil
}

// Upsert implements Store, keeping CreatedAt of an existing profile.
func (m *MemoryStore) Upsert(_ context.Context, p Profile) error {
	if !p.Synthetic || !ValidSex(p.InsurerSex) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := [2]string{p.TenantID, p.CustomerRef}
	if old, ok := m.m[k]; ok {
		p.CreatedAt = old.CreatedAt
	}
	m.m[k] = p
	return nil
}
