package feesvc

import (
	"context"
	"sort"
	"sync"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
)

// MemoryStore is a Store in memory, for tests and the window's demo mode. It
// keeps the same one-active-entry rules as migration 5001's unique indexes,
// and saves each write's audit event to its outbox as pending.
type MemoryStore struct {
	mu         sync.Mutex
	outbox     *audit.MemoryOutbox
	fees       map[string][]estimates.FeeEntry
	identities map[string]estimates.BillingIdentity
	clinicians map[string]estimates.ClinicianBilling
	selfPay    map[string]bool
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore whose writes enqueue their
// audit events on outbox.
func NewMemoryStore(outbox *audit.MemoryOutbox) *MemoryStore {
	return &MemoryStore{
		outbox:     outbox,
		fees:       map[string][]estimates.FeeEntry{},
		identities: map[string]estimates.BillingIdentity{},
		clinicians: map[string]estimates.ClinicianBilling{},
		selfPay:    map[string]bool{},
	}
}

func pairKey(a, b string) string { return a + "|" + b }

// ListFees implements Store.
func (s *MemoryStore) ListFees(ctx context.Context, tenantID string) ([]estimates.FeeEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]estimates.FeeEntry(nil), s.fees[tenantID]...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// GetFeeByCode implements Store.
func (s *MemoryStore) GetFeeByCode(ctx context.Context, tenantID, code string) (estimates.FeeEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.fees[tenantID] {
		if f.Active && f.Code == code {
			return f, nil
		}
	}
	return estimates.FeeEntry{}, ErrNotFound
}

// GetFeeByAppointmentType implements Store.
func (s *MemoryStore) GetFeeByAppointmentType(ctx context.Context, tenantID, typeID string) (estimates.FeeEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.fees[tenantID] {
		if f.Active && typeID != "" && f.AppointmentTypeID == typeID {
			return f, true, nil
		}
	}
	return estimates.FeeEntry{}, false, nil
}

// clashes reports whether another active entry of the clinic has f's code
// or appointment type. Callers hold the mutex.
func (s *MemoryStore) clashes(f estimates.FeeEntry) bool {
	if !f.Active {
		return false
	}
	for _, o := range s.fees[f.TenantID] {
		if o.ID == f.ID || !o.Active {
			continue
		}
		if o.Code == f.Code || (f.AppointmentTypeID != "" && o.AppointmentTypeID == f.AppointmentTypeID) {
			return true
		}
	}
	return false
}

// InsertFee implements Store.
func (s *MemoryStore) InsertFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.fees[f.TenantID] {
		if o.ID == f.ID {
			return ErrDuplicateActive
		}
	}
	if s.clashes(f) {
		return ErrDuplicateActive
	}
	s.fees[f.TenantID] = append(s.fees[f.TenantID], f)
	s.outbox.Enqueue(e, "")
	return nil
}

// UpdateFee implements Store.
func (s *MemoryStore) UpdateFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.fees[f.TenantID]
	for i := range list {
		if list[i].ID != f.ID {
			continue
		}
		if s.clashes(f) {
			return ErrDuplicateActive
		}
		list[i] = f
		s.outbox.Enqueue(e, "")
		return nil
	}
	return ErrNotFound
}

// GetIdentity implements Store.
func (s *MemoryStore) GetIdentity(ctx context.Context, tenantID string) (estimates.BillingIdentity, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.identities[tenantID]
	return b, ok, nil
}

// PutIdentity implements Store.
func (s *MemoryStore) PutIdentity(ctx context.Context, b estimates.BillingIdentity, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.identities[b.TenantID] = b
	s.outbox.Enqueue(e, "")
	return nil
}

// GetClinician implements Store.
func (s *MemoryStore) GetClinician(ctx context.Context, tenantID, userID string) (estimates.ClinicianBilling, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clinicians[pairKey(tenantID, userID)]
	return c, ok, nil
}

// PutClinician implements Store.
func (s *MemoryStore) PutClinician(ctx context.Context, c estimates.ClinicianBilling, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clinicians[pairKey(c.TenantID, c.UserID)] = c
	s.outbox.Enqueue(e, "")
	return nil
}

// GetSelfPay implements Store.
func (s *MemoryStore) GetSelfPay(ctx context.Context, tenantID, clientRef string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.selfPay[pairKey(tenantID, clientRef)]
	return v, ok, nil
}

// PutSelfPay implements Store.
func (s *MemoryStore) PutSelfPay(ctx context.Context, tenantID, clientRef string, selfPay bool, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selfPay[pairKey(tenantID, clientRef)] = selfPay
	s.outbox.Enqueue(e, "")
	return nil
}
