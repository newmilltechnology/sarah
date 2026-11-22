package paysvc

import (
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/modules/payments"
)

// MemoryStore is a Store in memory, for tests. It keeps the same rules the
// database keeps.
type MemoryStore struct {
	mu       sync.Mutex
	charges  map[string]payments.Charge
	payments map[string]payments.Payment
	refunds  []Refund
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{charges: map[string]payments.Charge{}, payments: map[string]payments.Payment{}}
}

// InsertCharge implements Store.
func (m *MemoryStore) InsertCharge(ctx context.Context, c payments.Charge, by string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.charges[c.ID]; ok {
		return ErrDuplicate
	}
	for _, o := range m.charges {
		if o.TenantID != c.TenantID || o.Kind != c.Kind || o.Voided {
			continue
		}
		if c.BookingRef != "" && o.BookingRef == c.BookingRef {
			return ErrDuplicate
		}
		if c.Period != "" && o.Period == c.Period {
			if c.AccountRef != "" && o.AccountRef == c.AccountRef {
				return ErrDuplicate
			}
			if c.AccountRef == "" && o.AccountRef == "" && o.CustomerRef == c.CustomerRef {
				return ErrDuplicate
			}
		}
	}
	m.charges[c.ID] = c
	return nil
}

// GetCharge implements Store.
func (m *MemoryStore) GetCharge(ctx context.Context, tenantID, chargeID string) (payments.Charge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.charges[chargeID]
	if !ok || c.TenantID != tenantID {
		return payments.Charge{}, ErrNotFound
	}
	return c, nil
}

// VoidCharge implements Store.
func (m *MemoryStore) VoidCharge(ctx context.Context, tenantID, chargeID, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.charges[chargeID]
	if !ok || c.TenantID != tenantID {
		return ErrNotFound
	}
	if c.Voided {
		return ErrAlreadyVoided
	}
	c.Voided, c.VoidedAt = true, &at
	m.charges[chargeID] = c
	return nil
}

// InsertPayment implements Store.
func (m *MemoryStore) InsertPayment(ctx context.Context, p payments.Payment, processorName, by string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.payments {
		if o.ID == p.ID || (o.TenantID == p.TenantID && o.IdempotencyKey == p.IdempotencyKey) {
			return ErrDuplicate
		}
	}
	m.payments[p.ID] = p
	return nil
}

// FinishPayment implements Store.
func (m *MemoryStore) FinishPayment(ctx context.Context, tenantID, paymentID string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (payments.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[paymentID]
	if !ok || p.TenantID != tenantID {
		return payments.Payment{}, ErrNotFound
	}
	if p.Status != payments.Pending || payments.PaymentTransition(p.Status, status) != nil {
		return payments.Payment{}, ErrNotPending
	}
	p.Status, p.ProcessorRef, p.UpdatedAt = status, processorRef, at
	m.payments[paymentID] = p
	return p, nil
}

// GetPayment implements Store.
func (m *MemoryStore) GetPayment(ctx context.Context, tenantID, paymentID string) (payments.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[paymentID]
	if !ok || p.TenantID != tenantID {
		return payments.Payment{}, ErrNotFound
	}
	return p, nil
}

// AddRefund implements Store.
func (m *MemoryStore) AddRefund(ctx context.Context, r Refund) (payments.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[r.PaymentID]
	if !ok || p.TenantID != r.TenantID {
		return payments.Payment{}, ErrNotFound
	}
	if p.Status != payments.Succeeded && p.Status != payments.PartlyRefunded {
		return payments.Payment{}, ErrNotRefundable
	}
	for _, o := range m.refunds {
		if o.TenantID == r.TenantID && o.IdempotencyKey == r.IdempotencyKey {
			return payments.Payment{}, ErrDuplicate
		}
	}
	total := p.Refunded.Cents + r.Amount.Cents
	if r.Amount.Cents <= 0 || total > p.Amount.Cents {
		return payments.Payment{}, ErrRefundTooLarge
	}
	p.Refunded = payments.Dollars(total)
	p.Status = payments.PartlyRefunded
	if total == p.Amount.Cents {
		p.Status = payments.Refunded
	}
	p.UpdatedAt = r.At
	m.payments[p.ID] = p
	m.refunds = append(m.refunds, r)
	return p, nil
}

// ListForCustomer implements Store.
func (m *MemoryStore) ListForCustomer(ctx context.Context, tenantID, customerID string) ([]payments.Charge, []payments.Payment, error) {
	return m.list(tenantID, func(customer, account string) bool { return account == "" && customer == customerID })
}

// ListForAccount implements Store.
func (m *MemoryStore) ListForAccount(ctx context.Context, tenantID, accountID string) ([]payments.Charge, []payments.Payment, error) {
	return m.list(tenantID, func(customer, account string) bool { return account == accountID })
}

func (m *MemoryStore) list(tenantID string, match func(customer, account string) bool) ([]payments.Charge, []payments.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var cs []payments.Charge
	for _, c := range m.charges {
		if c.TenantID == tenantID && match(c.CustomerRef, c.AccountRef) {
			cs = append(cs, c)
		}
	}
	var ps []payments.Payment
	for _, p := range m.payments {
		if p.TenantID == tenantID && match(p.CustomerRef, p.AccountRef) {
			ps = append(ps, p)
		}
	}
	sort.Slice(cs, func(i, j int) bool {
		if !cs[i].CreatedAt.Equal(cs[j].CreatedAt) {
			return cs[i].CreatedAt.Before(cs[j].CreatedAt)
		}
		return cs[i].ID < cs[j].ID
	})
	sort.Slice(ps, func(i, j int) bool {
		if !ps[i].CreatedAt.Equal(ps[j].CreatedAt) {
			return ps[i].CreatedAt.Before(ps[j].CreatedAt)
		}
		return ps[i].ID < ps[j].ID
	})
	return cs, ps, nil
}
