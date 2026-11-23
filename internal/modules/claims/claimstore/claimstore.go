// Package claimstore declares the storage the Claims module's service needs
// and an in-memory implementation for tests. The PostgreSQL implementation is
// package claimspg.
//
// Every method is scoped to one tenant. A read of a record of another tenant
// finds nothing. Writes accept only records that pass their Validate and
// carry Synthetic true, per the Synthetic-Data Rule v1. Errors carry no
// record value.
package claimstore

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/modules/claims"
)

// Errors a Store returns.
var (
	// ErrConflict means the write would break a uniqueness rule: an id or a
	// control number already used, or a submission set already recorded.
	ErrConflict = errors.New("claimstore: conflict")
	// ErrNotFound means the record a write refers to is not there for this
	// tenant.
	ErrNotFound = errors.New("claimstore: not found")
)

// Store is the Claims module's storage. Implementations must be safe for
// concurrent use.
type Store interface {
	// PutPayer inserts or replaces a payer by id.
	PutPayer(ctx context.Context, p claims.Payer) error
	// GetPayer returns a payer.
	GetPayer(ctx context.Context, tenantID, payerRef string) (claims.Payer, bool, error)
	// ListPayers returns a tenant's payers, by name then id.
	ListPayers(ctx context.Context, tenantID string) ([]claims.Payer, error)
	// PutCoverage inserts or replaces a coverage by id. Its payer must exist
	// in the tenant.
	PutCoverage(ctx context.Context, c claims.Coverage) error
	// ListCoverage returns a client's coverage, oldest effective first.
	ListCoverage(ctx context.Context, tenantID, clientRef string) ([]claims.Coverage, error)

	// InsertClaim writes a new claim with its lines. Its payer must exist.
	InsertClaim(ctx context.Context, c claims.Claim) error
	// UpdateDraft replaces the content of a claim whose stored status is
	// draft, lines included. It reports false, changing nothing, when the
	// claim is missing or no longer a draft.
	UpdateDraft(ctx context.Context, c claims.Claim) (bool, error)
	// SetStatus moves a claim from one status to another only when its
	// stored status is from. It reports false, changing nothing, otherwise.
	SetStatus(ctx context.Context, tenantID, claimID string, from, to claims.Status, at time.Time) (bool, error)
	// GetClaim returns a claim with its lines.
	GetClaim(ctx context.Context, tenantID, claimID string) (claims.Claim, bool, error)
	// ListClaims returns a client's claims, oldest first.
	ListClaims(ctx context.Context, tenantID, clientRef string) ([]claims.Claim, error)
	// ClaimByControlNumber finds a claim by its patient control number.
	ClaimByControlNumber(ctx context.Context, tenantID, controlNumber string) (claims.Claim, bool, error)

	// RecordSubmission records that a submission's set carried a claim.
	RecordSubmission(ctx context.Context, tenantID, claimID, submissionID, setControl, provider string, at time.Time) error
	// ClaimBySubmission finds the claim a submission's set carried.
	ClaimBySubmission(ctx context.Context, tenantID, submissionID, setControl string) (string, bool, error)

	// InsertRemittance writes a remittance. Its claim must exist.
	InsertRemittance(ctx context.Context, r claims.Remittance) error
	// ListRemittances returns a claim's remittances, oldest first.
	ListRemittances(ctx context.Context, tenantID, claimID string) ([]claims.Remittance, error)

	// Inbox is the durable clearinghouse inbox (inbox.go).
	Inbox
}

// ValidateRemittance checks what a store requires of a remittance before it
// writes one: lower-case uuids, valid group codes and CARCs, and Synthetic
// true. It never reports a value.
func ValidateRemittance(r claims.Remittance) error {
	for _, id := range []string{r.ID, r.TenantID, r.ClaimRef} {
		if claims.PatientControlNumber(id) == "" {
			return claims.ErrInvalid
		}
	}
	check := func(a []claims.Adjustment) error {
		for _, x := range a {
			if !x.Group.Valid() || !claims.ValidCARC(x.Reason) {
				return claims.ErrInvalid
			}
		}
		return nil
	}
	if err := check(r.Adjustments); err != nil {
		return err
	}
	for _, l := range r.Lines {
		if err := check(l.Adjustments); err != nil {
			return err
		}
	}
	if !r.Synthetic || r.ReceivedAt.IsZero() {
		return claims.ErrInvalid
	}
	return nil
}

type key struct{ tenant, id string }

type submissionKey struct{ tenant, submission, set string }

// MemoryStore is an in-memory Store for tests. It keeps private copies.
type MemoryStore struct {
	mu          sync.RWMutex
	payers      map[key]claims.Payer
	coverages   map[key]claims.Coverage
	claimRows   map[key]claims.Claim
	order       []key
	submissions map[submissionKey]string
	remits      map[key][]claims.Remittance
	remitIDs    map[string]bool
	inbox       map[inboxKey][]*inboxRow
	cursors     map[inboxKey]time.Time
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		payers: map[key]claims.Payer{}, coverages: map[key]claims.Coverage{}, claimRows: map[key]claims.Claim{},
		submissions: map[submissionKey]string{}, remits: map[key][]claims.Remittance{}, remitIDs: map[string]bool{},
	}
}

var _ Store = (*MemoryStore)(nil)

// PutPayer implements Store.
func (m *MemoryStore) PutPayer(ctx context.Context, p claims.Payer) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, other := range m.payers {
		if k.tenant == p.TenantID && other.PayerID == p.PayerID && other.ID != p.ID {
			return ErrConflict
		}
	}
	m.payers[key{p.TenantID, p.ID}] = p
	return nil
}

// GetPayer implements Store.
func (m *MemoryStore) GetPayer(ctx context.Context, tenantID, payerRef string) (claims.Payer, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.payers[key{tenantID, payerRef}]
	return p, ok, nil
}

// ListPayers implements Store.
func (m *MemoryStore) ListPayers(ctx context.Context, tenantID string) ([]claims.Payer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []claims.Payer
	for k, p := range m.payers {
		if k.tenant == tenantID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// PutCoverage implements Store.
func (m *MemoryStore) PutCoverage(ctx context.Context, c claims.Coverage) error {
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.payers[key{c.TenantID, c.PayerRef}]; !ok {
		return ErrNotFound
	}
	m.coverages[key{c.TenantID, c.ID}] = copyCoverage(c)
	return nil
}

// copyCoverage returns c with its pointers copied, so neither the caller nor
// the store can change the other's value.
func copyCoverage(c claims.Coverage) claims.Coverage {
	if c.EffectiveTo != nil {
		to := *c.EffectiveTo
		c.EffectiveTo = &to
	}
	if c.Subscriber != nil {
		s := *c.Subscriber
		c.Subscriber = &s
	}
	return c
}

// ListCoverage implements Store.
func (m *MemoryStore) ListCoverage(ctx context.Context, tenantID, clientRef string) ([]claims.Coverage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []claims.Coverage
	for k, c := range m.coverages {
		if k.tenant == tenantID && c.ClientRef == clientRef {
			out = append(out, copyCoverage(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].EffectiveFrom.Equal(out[j].EffectiveFrom) {
			return out[i].EffectiveFrom.Before(out[j].EffectiveFrom)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// InsertClaim implements Store.
func (m *MemoryStore) InsertClaim(ctx context.Context, c claims.Claim) error {
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.payers[key{c.TenantID, c.PayerRef}]; !ok {
		return ErrNotFound
	}
	k := key{c.TenantID, c.ID}
	if _, ok := m.claimRows[k]; ok {
		return ErrConflict
	}
	pcn := claims.PatientControlNumber(c.ID)
	for kk, other := range m.claimRows {
		if kk.tenant == c.TenantID && claims.PatientControlNumber(other.ID) == pcn {
			return ErrConflict
		}
	}
	m.claimRows[k] = c.Clone()
	m.order = append(m.order, k)
	return nil
}

// UpdateDraft implements Store.
func (m *MemoryStore) UpdateDraft(ctx context.Context, c claims.Claim) (bool, error) {
	if err := c.Validate(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key{c.TenantID, c.ID}
	old, ok := m.claimRows[k]
	if !ok || old.Status != claims.StatusDraft || c.Status != claims.StatusDraft {
		return false, nil
	}
	if _, ok := m.payers[key{c.TenantID, c.PayerRef}]; !ok {
		return false, ErrNotFound
	}
	c.CreatedAt = old.CreatedAt
	c.ClientRef = old.ClientRef
	m.claimRows[k] = c.Clone()
	return true, nil
}

// SetStatus implements Store.
func (m *MemoryStore) SetStatus(ctx context.Context, tenantID, claimID string, from, to claims.Status, at time.Time) (bool, error) {
	if !to.Valid() {
		return false, claims.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key{tenantID, claimID}
	c, ok := m.claimRows[k]
	if !ok || c.Status != from {
		return false, nil
	}
	c.Status = to
	c.UpdatedAt = at
	m.claimRows[k] = c
	return true, nil
}

// GetClaim implements Store.
func (m *MemoryStore) GetClaim(ctx context.Context, tenantID, claimID string) (claims.Claim, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.claimRows[key{tenantID, claimID}]
	return c.Clone(), ok, nil
}

// ListClaims implements Store.
func (m *MemoryStore) ListClaims(ctx context.Context, tenantID, clientRef string) ([]claims.Claim, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []claims.Claim
	for _, k := range m.order {
		c := m.claimRows[k]
		if k.tenant == tenantID && c.ClientRef == clientRef {
			out = append(out, c.Clone())
		}
	}
	return out, nil
}

// ClaimByControlNumber implements Store.
func (m *MemoryStore) ClaimByControlNumber(ctx context.Context, tenantID, controlNumber string) (claims.Claim, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for k, c := range m.claimRows {
		if k.tenant == tenantID && claims.PatientControlNumber(c.ID) == controlNumber {
			return c.Clone(), true, nil
		}
	}
	return claims.Claim{}, false, nil
}

// RecordSubmission implements Store.
func (m *MemoryStore) RecordSubmission(ctx context.Context, tenantID, claimID, submissionID, setControl, provider string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.claimRows[key{tenantID, claimID}]; !ok {
		return ErrNotFound
	}
	k := submissionKey{tenantID, submissionID, setControl}
	if _, ok := m.submissions[k]; ok {
		return ErrConflict
	}
	m.submissions[k] = claimID
	return nil
}

// ClaimBySubmission implements Store.
func (m *MemoryStore) ClaimBySubmission(ctx context.Context, tenantID, submissionID, setControl string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.submissions[submissionKey{tenantID, submissionID, setControl}]
	return id, ok, nil
}

// InsertRemittance implements Store.
func (m *MemoryStore) InsertRemittance(ctx context.Context, r claims.Remittance) error {
	if err := ValidateRemittance(r); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.claimRows[key{r.TenantID, r.ClaimRef}]; !ok {
		return ErrNotFound
	}
	if m.remitIDs[r.ID] {
		return ErrConflict
	}
	m.remitIDs[r.ID] = true
	k := key{r.TenantID, r.ClaimRef}
	m.remits[k] = append(m.remits[k], r.Clone())
	return nil
}

// ListRemittances implements Store.
func (m *MemoryStore) ListRemittances(ctx context.Context, tenantID, claimID string) ([]claims.Remittance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []claims.Remittance
	for _, r := range m.remits[key{tenantID, claimID}] {
		out = append(out, r.Clone())
	}
	return out, nil
}
