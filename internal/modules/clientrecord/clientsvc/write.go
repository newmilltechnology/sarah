package clientsvc

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientperm"
	"newmill-platform/internal/phiguard"
)

const (
	writeAuditActionCreate = "client_record.create"
	writeAuditActionUpdate = "client_record.update"
	writeAuditActionStatus = "client_record.status"
)

// ErrExists means a client record with the same id already exists in a tenant.
var ErrExists = errors.New("clientsvc: client record already exists")

// ErrArchived means the stored client record is archived and read-only.
var ErrArchived = errors.New("clientsvc: archived client record is read-only")

// ErrConflict means a status change did not match the stored status.
var ErrConflict = errors.New("clientsvc: status change conflicts with the stored status")

// WriteStore writes client records. Implementations must be safe for
// concurrent use.
type WriteStore interface {
	// Insert stores a new client record.
	Insert(ctx context.Context, c clientrecord.Client) error
	// UpdateDetails replaces every field of the stored client except ID,
	// TenantID, Status, ArchivedAt, CreatedAt and Synthetic. It reports false
	// when no such client exists or the stored client is archived.
	UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error)
	// SetStatus changes the stored status only if it is still from. It sets
	// ArchivedAt to at when to is archived and to nil otherwise, sets UpdatedAt
	// to at, and reports false when no client matched.
	SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error)
}

// Insert implements WriteStore. Per the Synthetic-Data Rule v1 it refuses a
// client that does not carry Synthetic true, and it refuses an id that already
// exists in that tenant. It stores a private copy.
func (m *MemoryStore) Insert(ctx context.Context, c clientrecord.Client) error {
	_ = ctx
	if !c.Synthetic {
		return ErrNotSynthetic
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = make(map[storeKey]clientrecord.Client)
	}
	key := storeKey{tenantID: c.TenantID, clientID: c.ID}
	if _, exists := m.items[key]; exists {
		return ErrExists
	}
	m.items[key] = cloneClient(c)
	return nil
}

// UpdateDetails implements WriteStore. Every field of the stored client is
// replaced except ID, TenantID, Status, ArchivedAt, CreatedAt and Synthetic.
// It reports false when no such client exists or the stored client is archived,
// and changes nothing in either case. It stores a private copy.
func (m *MemoryStore) UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	key := storeKey{tenantID: c.TenantID, clientID: c.ID}
	stored, ok := m.items[key]
	if !ok || stored.Status == clientrecord.StatusArchived {
		return false, nil
	}
	c.ID = stored.ID
	c.TenantID = stored.TenantID
	c.Status = stored.Status
	c.ArchivedAt = stored.ArchivedAt
	c.CreatedAt = stored.CreatedAt
	c.Synthetic = stored.Synthetic
	m.items[key] = cloneClient(c)
	return true, nil
}

// SetStatus implements WriteStore. It changes the status only if the stored
// status is still from, sets ArchivedAt to at when to is archived and to nil
// otherwise, sets UpdatedAt to at, and reports false when no client matched.
func (m *MemoryStore) SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	key := storeKey{tenantID: tenantID, clientID: clientID}
	stored, ok := m.items[key]
	if !ok || stored.Status != from {
		return false, nil
	}
	stored.Status = to
	if to == clientrecord.StatusArchived {
		archivedAt := at
		stored.ArchivedAt = &archivedAt
	} else {
		stored.ArchivedAt = nil
	}
	stored.UpdatedAt = at
	m.items[key] = cloneClient(stored)
	return true, nil
}

// writeNow returns the current time in UTC cut to microseconds.
func writeNow() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// writeNewUUID returns a new random uuid version 4 in canonical lower-case form.
func writeNewUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// writeAudit writes the one audit event this call owes and returns a
// fail-closed error carrying the internal code when the write fails.
func (s *Service) writeAudit(ctx context.Context, tenantID, actorUserID, clientID, action string, oc outcome) error {
	if tenantID == "" {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	e := audit.Event{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      action,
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

// writeGuard applies the same tenant guard as resolve. An actor with no tenant
// of its own gets not found with no audit event. A caller asking about another
// tenant gets not found and one cross-tenant audit event in the actor's chain.
func (s *Service) writeGuard(ctx context.Context, tenantID string, actor authz.Actor, clientID, action string) error {
	if actor.TenantID == "" {
		return clientapi.ErrNotFound
	}
	if tenantID != actor.TenantID {
		if aerr := s.writeAudit(ctx, actor.TenantID, actor.UserID, clientID, action, outcomeCrossTenant); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}
	return nil
}

// writeStoreAssert finds the WriteStore by asserting s.store. If the Store does
// not implement WriteStore, it audits one error event and returns the internal
// code.
func (s *Service) writeStoreAssert(ctx context.Context, tenantID, actorUserID, clientID, action string) (WriteStore, error) {
	ws, ok := s.store.(WriteStore)
	if !ok {
		if aerr := s.writeAudit(ctx, tenantID, actorUserID, clientID, action, outcomeError); aerr != nil {
			return nil, aerr
		}
		return nil, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return ws, nil
}

// writePolicy gets the tenant policy, auditing one error event and returning
// the internal code when the Policies source fails.
func (s *Service) writePolicy(ctx context.Context, tenantID, actorUserID, clientID, action string) (authz.Policy, error) {
	policy, err := s.policies.Policy(ctx, tenantID)
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actorUserID, clientID, action, outcomeError); aerr != nil {
			return authz.Policy{}, aerr
		}
		return authz.Policy{}, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return policy, nil
}

// writeForbidden returns the client-facing forbidden code.
func writeForbidden() error {
	return &phiguard.ClientError{Code: phiguard.ErrForbidden}
}

// CreateClient creates a new client record in tenantID. It sets a fresh id,
// tenant, active status, no archive time and the creation and update times,
// validates the record, and only then stores it.
func (s *Service) CreateClient(ctx context.Context, tenantID string, actor authz.Actor, c clientrecord.Client) (string, error) {
	const action = writeAuditActionCreate

	if err := s.writeGuard(ctx, tenantID, actor, "", action); err != nil {
		return "", err
	}
	ws, err := s.writeStoreAssert(ctx, tenantID, actor.UserID, "", action)
	if err != nil {
		return "", err
	}
	policy, err := s.writePolicy(ctx, tenantID, actor.UserID, "", action)
	if err != nil {
		return "", err
	}

	obj := authz.Object{TenantID: tenantID, Type: auditObjectType}
	d := policy.Decide(actor, authz.ActionWrite, obj, phiguard.P1)
	if !d.Allowed || !clientperm.Allowed(actor.Role, false, clientperm.GroupContact, clientperm.ActionWrite) {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, "", action, outcomeDenied); aerr != nil {
			return "", aerr
		}
		return "", writeForbidden()
	}

	id, err := writeNewUUID()
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, "", action, outcomeError); aerr != nil {
			return "", aerr
		}
		return "", &phiguard.ClientError{Code: phiguard.ErrInternal}
	}

	now := writeNow()
	c.ID = id
	c.TenantID = tenantID
	c.Status = clientrecord.StatusActive
	c.ArchivedAt = nil
	c.CreatedAt = now
	c.UpdatedAt = now

	if err := clientrecord.Validate(c); err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, id, action, outcomeDenied); aerr != nil {
			return "", aerr
		}
		return "", &phiguard.ClientError{Code: phiguard.ErrInvalid}
	}

	if err := ws.Insert(ctx, c); err != nil {
		if errors.Is(err, ErrNotSynthetic) || errors.Is(err, ErrExists) {
			if aerr := s.writeAudit(ctx, tenantID, actor.UserID, id, action, outcomeDenied); aerr != nil {
				return "", aerr
			}
			return "", writeForbidden()
		}
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, id, action, outcomeError); aerr != nil {
			return "", aerr
		}
		return "", &phiguard.ClientError{Code: phiguard.ErrInternal}
	}

	if aerr := s.writeAudit(ctx, tenantID, actor.UserID, id, action, outcomeAllowed); aerr != nil {
		return "", aerr
	}
	return id, nil
}

// UpdateDetails updates the mutable fields of an existing client record. The
// visibility decision runs before the store is read. Immutable fields are kept
// from the stored record, an archived record is refused, and the updated
// record is validated before it is stored.
func (s *Service) UpdateDetails(ctx context.Context, tenantID string, actor authz.Actor, c clientrecord.Client) error {
	const action = writeAuditActionUpdate

	if err := s.writeGuard(ctx, tenantID, actor, c.ID, action); err != nil {
		return err
	}
	ws, err := s.writeStoreAssert(ctx, tenantID, actor.UserID, c.ID, action)
	if err != nil {
		return err
	}
	policy, err := s.writePolicy(ctx, tenantID, actor.UserID, c.ID, action)
	if err != nil {
		return err
	}

	obj := authz.Object{TenantID: tenantID, Type: auditObjectType, ID: c.ID, ClientRef: c.ID}
	d := policy.Decide(actor, authz.ActionWrite, obj, phiguard.P1)
	onTeam := policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, actor.UserID, c.ID)
	if !d.Allowed || !clientperm.Allowed(actor.Role, onTeam, clientperm.GroupContact, clientperm.ActionWrite) {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}

	stored, found, err := s.store.Get(ctx, tenantID, c.ID)
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeError); aerr != nil {
			return aerr
		}
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if !found {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeNotFound); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}
	if stored.Status == clientrecord.StatusArchived {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return ErrArchived
	}

	now := writeNow()
	c.ID = stored.ID
	c.TenantID = stored.TenantID
	c.Status = stored.Status
	c.ArchivedAt = stored.ArchivedAt
	c.CreatedAt = stored.CreatedAt
	c.Synthetic = stored.Synthetic
	c.UpdatedAt = now

	if err := clientrecord.Validate(c); err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return &phiguard.ClientError{Code: phiguard.ErrInvalid}
	}

	updated, err := ws.UpdateDetails(ctx, c)
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeError); aerr != nil {
			return aerr
		}
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if !updated {
		reread, found, err := s.store.Get(ctx, tenantID, c.ID)
		if err != nil {
			if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeError); aerr != nil {
				return aerr
			}
			return &phiguard.ClientError{Code: phiguard.ErrInternal}
		}
		if found && reread.Status == clientrecord.StatusArchived {
			if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeDenied); aerr != nil {
				return aerr
			}
			return ErrArchived
		}
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeNotFound); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}

	if aerr := s.writeAudit(ctx, tenantID, actor.UserID, c.ID, action, outcomeAllowed); aerr != nil {
		return aerr
	}
	return nil
}

// SetStatus changes a client's status. Visibility is checked first, then the
// archive permission is checked, then the stored client is read and the
// transition is applied.
func (s *Service) SetStatus(ctx context.Context, tenantID string, actor authz.Actor, clientID string, to clientrecord.Status) error {
	const action = writeAuditActionStatus

	if err := s.writeGuard(ctx, tenantID, actor, clientID, action); err != nil {
		return err
	}
	ws, err := s.writeStoreAssert(ctx, tenantID, actor.UserID, clientID, action)
	if err != nil {
		return err
	}
	policy, err := s.writePolicy(ctx, tenantID, actor.UserID, clientID, action)
	if err != nil {
		return err
	}

	obj := authz.Object{TenantID: tenantID, Type: auditObjectType, ID: clientID, ClientRef: clientID}
	d := policy.Decide(actor, authz.ActionWrite, obj, phiguard.P1)
	onTeam := policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, actor.UserID, clientID)
	if !d.Allowed || !clientperm.Allowed(actor.Role, onTeam, clientperm.GroupContact, clientperm.ActionWrite) {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}
	if !clientperm.Allowed(actor.Role, onTeam, clientperm.GroupContact, clientperm.ActionArchive) {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return writeForbidden()
	}

	stored, found, err := s.store.Get(ctx, tenantID, clientID)
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeError); aerr != nil {
			return aerr
		}
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if !found {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeNotFound); aerr != nil {
			return aerr
		}
		return clientapi.ErrNotFound
	}

	if err := clientrecord.Transition(stored.Status, to); err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return err
	}

	now := writeNow()
	changed, err := ws.SetStatus(ctx, tenantID, clientID, stored.Status, to, now)
	if err != nil {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeError); aerr != nil {
			return aerr
		}
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if !changed {
		if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeDenied); aerr != nil {
			return aerr
		}
		return ErrConflict
	}

	if aerr := s.writeAudit(ctx, tenantID, actor.UserID, clientID, action, outcomeAllowed); aerr != nil {
		return aerr
	}
	return nil
}
