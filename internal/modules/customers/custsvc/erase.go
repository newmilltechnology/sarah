package custsvc

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/phiguard"
)

const auditErase = "customers.erase"

// EraseStore erases a customer's personal data. Erase, in one transaction,
// blanks every P1 field (names, date of birth, contact, address and
// emergency contact), sets every consent flag false, sets the status
// archived (archived_at kept when already set) and erased_at to at. It
// reports false when no such customer exists or it is already erased.
type EraseStore interface {
	Erase(ctx context.Context, tenantID, customerID string, at time.Time) (bool, error)
}

// DocumentEraser erases every document filed under one owner record, for a
// system job. The documents module offers no such call yet; see
// SetDocumentEraser.
type DocumentEraser interface {
	EraseOwned(ctx context.Context, job authz.SystemJob, tenantID, ownerType, ownerID string) error
}

// OwnerType is the documents owner type of a customer record.
const OwnerType = "customer"

// SetDocumentEraser gives Erase the documents to erase with a customer.
// Call it in a Data hook, before the server serves.
func (s *Service) SetDocumentEraser(d DocumentEraser) { s.docs = d }

// Erase erases customerID's personal data for good, for a system job. It is
// refused with custapi.ErrEraseNotAllowed when any layer called
// Registry.ForbidErase. Otherwise the audit row is written first, the record
// is blanked in one transaction (EraseStore.Erase), and every document owned
// by ("customer", id) is erased through the DocumentEraser when one is set.
// An unknown or already erased customer is custapi.ErrNotFound. After it,
// GetSummary shows the layer's Former word.
func (s *Service) Erase(ctx context.Context, job authz.SystemJob, tenantID, customerID string) error {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return custapi.ErrNotFound
	}
	rec := func(oc outcome) error {
		return s.jobRecord(ctx, tenantID, auditErase, auditObjectType, customerID, job.Source(), oc)
	}
	if s.reg.eraseForbidden() {
		if err := rec(outcomeDenied); err != nil {
			return err
		}
		return custapi.ErrEraseNotAllowed
	}
	es, ok := s.store.(EraseStore)
	if !ok {
		_ = rec(outcomeError)
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if err := rec(outcomeAllowed); err != nil {
		return err
	}
	erased, err := es.Erase(ctx, tenantID, customerID, writeNow())
	if err != nil {
		_ = rec(outcomeError)
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	if !erased {
		_ = rec(outcomeNotFound)
		return custapi.ErrNotFound
	}
	if s.docs != nil {
		if err := s.docs.EraseOwned(ctx, job, tenantID, OwnerType, customerID); err != nil {
			_ = rec(outcomeError)
			return &phiguard.ClientError{Code: phiguard.ErrInternal}
		}
	}
	return nil
}

// Erase implements EraseStore.
func (m *MemoryStore) Erase(ctx context.Context, tenantID, customerID string, at time.Time) (bool, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	key := storeKey{tenantID: tenantID, customerID: customerID}
	c, ok := m.items[key]
	if !ok || c.ErasedAt != nil {
		return false, nil
	}
	erasedAt := at
	archivedAt := c.ArchivedAt
	if archivedAt == nil {
		archivedAt = &erasedAt
	}
	m.items[key] = customers.Customer{
		ID: c.ID, TenantID: c.TenantID, Status: customers.StatusArchived,
		CreatedAt: c.CreatedAt, UpdatedAt: at, ArchivedAt: archivedAt, ErasedAt: &erasedAt,
		Synthetic: c.Synthetic,
	}
	return true, nil
}
