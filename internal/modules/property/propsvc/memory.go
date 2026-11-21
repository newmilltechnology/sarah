package propsvc

import (
	"bytes"
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
)

// MemoryStore is a Store in memory, for tests. It keeps the rules the
// database keeps.
type MemoryStore struct {
	mu         sync.Mutex
	properties map[string]property.Property
	units      map[string]property.Unit
	residents  map[string]property.Resident
	leases     map[string]property.Lease
	charges    map[string]property.Charge
	payments   map[string]property.Payment
	refundKeys map[string]bool
	requests   map[string]property.Request
	vendors    map[string]property.Vendor
	staff      map[string]string // user id -> tenant id, for StaffAssignable
	vendorUser map[string]string // vendor-role user id -> tenant id
	members    map[string]string // vendor-role user id -> vendor id, current links
	media      map[string]property.Media
	documents  map[string]property.Document
	content    map[string][]byte
	deposits   map[string]property.DepositItem
	settled    map[string]property.DepositSettlement // by lease id
	seq        int64
	order      map[string]int64 // insertion order, for stable lists
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		properties: map[string]property.Property{}, units: map[string]property.Unit{},
		residents: map[string]property.Resident{}, leases: map[string]property.Lease{},
		charges: map[string]property.Charge{}, payments: map[string]property.Payment{},
		refundKeys: map[string]bool{}, requests: map[string]property.Request{},
		vendors: map[string]property.Vendor{}, staff: map[string]string{},
		vendorUser: map[string]string{}, members: map[string]string{}, media: map[string]property.Media{},
		documents: map[string]property.Document{}, content: map[string][]byte{}, order: map[string]int64{},
		deposits: map[string]property.DepositItem{}, settled: map[string]property.DepositSettlement{},
	}
}

func (m *MemoryStore) mark(id string) { m.seq++; m.order[id] = m.seq }

func byOrder[T any](m *MemoryStore, rows []T, id func(T) string, newestFirst bool) []T {
	sort.Slice(rows, func(i, j int) bool {
		a, b := m.order[id(rows[i])], m.order[id(rows[j])]
		if newestFirst {
			return a > b
		}
		return a < b
	})
	return rows
}

// InsertProperty implements Store.
func (m *MemoryStore) InsertProperty(ctx context.Context, p property.Property, by string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.properties[p.ID]; ok {
		return ErrDuplicate
	}
	m.properties[p.ID] = p
	m.mark(p.ID)
	return nil
}

// UpdateProperty implements Store.
func (m *MemoryStore) UpdateProperty(ctx context.Context, p property.Property) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.properties[p.ID]
	if !ok || old.TenantID != p.TenantID {
		return ErrNotFound
	}
	p.CreatedAt, p.Synthetic = old.CreatedAt, old.Synthetic
	m.properties[p.ID] = p
	return nil
}

// GetProperty implements Store.
func (m *MemoryStore) GetProperty(ctx context.Context, tenantID, id string) (property.Property, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.properties[id]
	if !ok || p.TenantID != tenantID {
		return property.Property{}, ErrNotFound
	}
	return p, nil
}

// ListProperties implements Store, by name.
func (m *MemoryStore) ListProperties(ctx context.Context, tenantID string) ([]property.Property, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Property
	for _, p := range m.properties {
		if p.TenantID == tenantID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// InsertUnit implements Store.
func (m *MemoryStore) InsertUnit(ctx context.Context, u property.Unit, by string) error {
	if err := u.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.properties[u.PropertyID]; !ok || p.TenantID != u.TenantID {
		return ErrNotFound
	}
	if _, ok := m.units[u.ID]; ok {
		return ErrDuplicate
	}
	for _, o := range m.units {
		if o.TenantID == u.TenantID && o.PropertyID == u.PropertyID && o.Label == u.Label {
			return ErrDuplicate
		}
	}
	m.units[u.ID] = u
	m.mark(u.ID)
	return nil
}

// UpdateUnit implements Store.
func (m *MemoryStore) UpdateUnit(ctx context.Context, u property.Unit) error {
	if err := u.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.units[u.ID]
	if !ok || old.TenantID != u.TenantID {
		return ErrNotFound
	}
	for _, o := range m.units {
		if o.ID != u.ID && o.TenantID == u.TenantID && o.PropertyID == old.PropertyID && o.Label == u.Label {
			return ErrDuplicate
		}
	}
	u.PropertyID, u.CreatedAt, u.Synthetic = old.PropertyID, old.CreatedAt, old.Synthetic
	m.units[u.ID] = u
	return nil
}

// GetUnit implements Store.
func (m *MemoryStore) GetUnit(ctx context.Context, tenantID, id string) (property.Unit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.units[id]
	if !ok || u.TenantID != tenantID {
		return property.Unit{}, ErrNotFound
	}
	return u, nil
}

// ListUnits implements Store, by label.
func (m *MemoryStore) ListUnits(ctx context.Context, tenantID, propertyID string) ([]property.Unit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Unit
	for _, u := range m.units {
		if u.TenantID == tenantID && u.PropertyID == propertyID {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

// InsertResident implements Store.
func (m *MemoryStore) InsertResident(ctx context.Context, r property.Resident, by string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.residents[r.ID]; ok {
		return ErrDuplicate
	}
	m.residents[r.ID] = r
	m.mark(r.ID)
	return nil
}

// UpdateResident implements Store.
func (m *MemoryStore) UpdateResident(ctx context.Context, r property.Resident) error {
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.residents[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if old.ErasedAt != nil || r.ErasedAt != nil {
		return ErrConflict
	}
	r.CreatedAt, r.Synthetic = old.CreatedAt, old.Synthetic
	m.residents[r.ID] = r
	return nil
}

// GetResident implements Store.
func (m *MemoryStore) GetResident(ctx context.Context, tenantID, id string) (property.Resident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.residents[id]
	if !ok || r.TenantID != tenantID {
		return property.Resident{}, ErrNotFound
	}
	return r, nil
}

// ListResidents implements Store, by last then first name.
func (m *MemoryStore) ListResidents(ctx context.Context, tenantID string) ([]property.Resident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Resident
	for _, r := range m.residents {
		if r.TenantID == tenantID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastName != out[j].LastName {
			return out[i].LastName < out[j].LastName
		}
		return out[i].FirstName < out[j].FirstName
	})
	return out, nil
}

func copyLease(l property.Lease) property.Lease {
	l.ResidentIDs = append([]string(nil), l.ResidentIDs...)
	return l
}

// InsertLease implements Store.
func (m *MemoryStore) InsertLease(ctx context.Context, l property.Lease, by string) error {
	if err := l.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.units[l.UnitID]; !ok || u.TenantID != l.TenantID {
		return ErrNotFound
	}
	for _, r := range l.ResidentIDs {
		if res, ok := m.residents[r]; !ok || res.TenantID != l.TenantID {
			return ErrNotFound
		}
	}
	if _, ok := m.leases[l.ID]; ok {
		return ErrDuplicate
	}
	if l.Status == property.Active {
		for _, o := range m.leases {
			if o.TenantID == l.TenantID && o.UnitID == l.UnitID && o.Status == property.Active {
				return ErrConflict
			}
		}
	}
	m.leases[l.ID] = copyLease(l)
	m.mark(l.ID)
	return nil
}

// GetLease implements Store.
func (m *MemoryStore) GetLease(ctx context.Context, tenantID, id string) (property.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || l.TenantID != tenantID {
		return property.Lease{}, ErrNotFound
	}
	return copyLease(l), nil
}

// ListLeases implements Store.
func (m *MemoryStore) ListLeases(ctx context.Context, tenantID, unitID string) ([]property.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Lease
	for _, l := range m.leases {
		if l.TenantID == tenantID && (unitID == "" || l.UnitID == unitID) {
			out = append(out, copyLease(l))
		}
	}
	return byOrder(m, out, func(l property.Lease) string { return l.ID }, true), nil
}

// ActiveLeases implements Store.
func (m *MemoryStore) ActiveLeases(ctx context.Context, tenantID string) ([]property.Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Lease
	for _, l := range m.leases {
		if l.TenantID == tenantID && l.Status == property.Active {
			out = append(out, copyLease(l))
		}
	}
	return byOrder(m, out, func(l property.Lease) string { return l.ID }, false), nil
}

// ActivateLease implements Store.
func (m *MemoryStore) ActivateLease(ctx context.Context, tenantID, leaseID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[leaseID]
	if !ok || l.TenantID != tenantID {
		return ErrNotFound
	}
	if l.Status != property.Draft {
		return ErrConflict
	}
	for _, o := range m.leases {
		if o.TenantID == tenantID && o.UnitID == l.UnitID && o.Status == property.Active {
			return ErrConflict
		}
	}
	l.Status = property.Active
	m.leases[leaseID] = l
	u := m.units[l.UnitID]
	u.Status = property.Occupied
	m.units[l.UnitID] = u
	return nil
}

// EndLease implements Store.
func (m *MemoryStore) EndLease(ctx context.Context, tenantID, leaseID string, on time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[leaseID]
	if !ok || l.TenantID != tenantID {
		return ErrNotFound
	}
	if l.Status == property.Ended {
		return ErrConflict
	}
	wasActive := l.Status == property.Active
	l.Status, l.EndedOn = property.Ended, &on
	m.leases[leaseID] = l
	if wasActive {
		u := m.units[l.UnitID]
		u.Status = property.Vacant
		m.units[l.UnitID] = u
	}
	return nil
}

// InsertCharge implements Store.
func (m *MemoryStore) InsertCharge(ctx context.Context, c property.Charge, by string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[c.LeaseID]; !ok || l.TenantID != c.TenantID {
		return ErrNotFound
	}
	if _, ok := m.charges[c.ID]; ok {
		return ErrDuplicate
	}
	if c.Period != "" {
		for _, o := range m.charges {
			if o.TenantID == c.TenantID && o.LeaseID == c.LeaseID && o.Kind == c.Kind && o.Period == c.Period && !o.Voided {
				return ErrDuplicate
			}
		}
	}
	m.charges[c.ID] = c
	m.mark(c.ID)
	return nil
}

// GetCharge implements Store.
func (m *MemoryStore) GetCharge(ctx context.Context, tenantID, id string) (property.Charge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.charges[id]
	if !ok || c.TenantID != tenantID {
		return property.Charge{}, ErrNotFound
	}
	return c, nil
}

// VoidCharge implements Store.
func (m *MemoryStore) VoidCharge(ctx context.Context, tenantID, id, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.charges[id]
	if !ok || c.TenantID != tenantID {
		return ErrNotFound
	}
	if c.Voided {
		return ErrAlreadyVoided
	}
	c.Voided, c.VoidedAt = true, &at
	m.charges[id] = c
	return nil
}

// InsertPayment implements Store.
func (m *MemoryStore) InsertPayment(ctx context.Context, p property.Payment, processorName, by string) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[p.LeaseID]; !ok || l.TenantID != p.TenantID {
		return ErrNotFound
	}
	if _, ok := m.payments[p.ID]; ok {
		return ErrDuplicate
	}
	for _, o := range m.payments {
		if o.TenantID == p.TenantID && o.IdempotencyKey == p.IdempotencyKey {
			return ErrDuplicate
		}
	}
	m.payments[p.ID] = p
	m.mark(p.ID)
	return nil
}

// FinishPayment implements Store.
func (m *MemoryStore) FinishPayment(ctx context.Context, tenantID, id string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (property.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[id]
	if !ok || p.TenantID != tenantID {
		return property.Payment{}, ErrNotFound
	}
	if p.Status != payments.Pending || (status != payments.Succeeded && status != payments.Failed) {
		return property.Payment{}, ErrNotPending
	}
	p.Status, p.ProcessorRef, p.UpdatedAt = status, processorRef, at
	m.payments[id] = p
	return p, nil
}

// GetPayment implements Store.
func (m *MemoryStore) GetPayment(ctx context.Context, tenantID, id string) (property.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[id]
	if !ok || p.TenantID != tenantID {
		return property.Payment{}, ErrNotFound
	}
	return p, nil
}

// AddRefund implements Store.
func (m *MemoryStore) AddRefund(ctx context.Context, r Refund) (property.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[r.PaymentID]
	if !ok || p.TenantID != r.TenantID {
		return property.Payment{}, ErrNotFound
	}
	if p.Status != payments.Succeeded && p.Status != payments.PartlyRefunded {
		return property.Payment{}, ErrNotRefundable
	}
	if r.Amount.Cents <= 0 || p.Refunded.Cents+r.Amount.Cents > p.Amount.Cents {
		return property.Payment{}, ErrRefundTooLarge
	}
	if m.refundKeys[r.TenantID+"|"+r.IdempotencyKey] {
		return property.Payment{}, ErrDuplicate
	}
	m.refundKeys[r.TenantID+"|"+r.IdempotencyKey] = true
	p.Refunded = payments.Dollars(p.Refunded.Cents + r.Amount.Cents)
	p.Status = payments.PartlyRefunded
	if p.Refunded.Cents == p.Amount.Cents {
		p.Status = payments.Refunded
	}
	p.UpdatedAt = r.At
	m.payments[p.ID] = p
	return p, nil
}

// Ledger implements Store.
func (m *MemoryStore) Ledger(ctx context.Context, tenantID, leaseID string) ([]property.Charge, []property.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var cs []property.Charge
	for _, c := range m.charges {
		if c.TenantID == tenantID && c.LeaseID == leaseID {
			cs = append(cs, c)
		}
	}
	var ps []property.Payment
	for _, p := range m.payments {
		if p.TenantID == tenantID && p.LeaseID == leaseID {
			ps = append(ps, p)
		}
	}
	return byOrder(m, cs, func(c property.Charge) string { return c.ID }, false),
		byOrder(m, ps, func(p property.Payment) string { return p.ID }, false), nil
}

// InsertRequest implements Store.
func (m *MemoryStore) InsertRequest(ctx context.Context, r property.Request, by string) error {
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.units[r.UnitID]; !ok || u.TenantID != r.TenantID {
		return ErrNotFound
	}
	if r.ResidentID != "" {
		if res, ok := m.residents[r.ResidentID]; !ok || res.TenantID != r.TenantID {
			return ErrNotFound
		}
	}
	if !m.assigneeOK(r) {
		return ErrNotFound
	}
	if _, ok := m.requests[r.ID]; ok {
		return ErrDuplicate
	}
	m.requests[r.ID] = r
	m.mark(r.ID)
	return nil
}

// GetRequest implements Store.
func (m *MemoryStore) GetRequest(ctx context.Context, tenantID, id string) (property.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[id]
	if !ok || r.TenantID != tenantID {
		return property.Request{}, ErrNotFound
	}
	return r, nil
}

// UpdateRequest implements Store.
func (m *MemoryStore) UpdateRequest(ctx context.Context, r property.Request, from property.RequestStatus) error {
	if err := r.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.requests[r.ID]
	if !ok || old.TenantID != r.TenantID {
		return ErrNotFound
	}
	if old.Status != from {
		return ErrConflict
	}
	if !m.assigneeOK(r) {
		return ErrNotFound
	}
	old.Status, old.Priority, old.ScheduledFor, old.ClosedAt, old.Details, old.UpdatedAt =
		r.Status, r.Priority, r.ScheduledFor, r.ClosedAt, r.Details, r.UpdatedAt
	old.AssigneeUserID, old.AssigneeVendorID, old.DeclineReason = r.AssigneeUserID, r.AssigneeVendorID, r.DeclineReason
	m.requests[r.ID] = old
	return nil
}

// ListRequests implements Store.
func (m *MemoryStore) ListRequests(ctx context.Context, tenantID string, openOnly bool) ([]property.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Request
	for _, r := range m.requests {
		if r.TenantID == tenantID && (!openOnly || !r.Status.Closed()) {
			out = append(out, r)
		}
	}
	return byOrder(m, out, func(r property.Request) string { return r.ID }, true), nil
}

// InsertDocument implements Store.
func (m *MemoryStore) InsertDocument(ctx context.Context, d property.Document, content []byte, by string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.documents[d.ID]; ok {
		return ErrDuplicate
	}
	if d.ByUpload && (content != nil || d.UploadID != "") {
		return ErrInvalid
	}
	m.documents[d.ID] = d
	if !d.ByUpload {
		m.content[d.ID] = bytes.Clone(content)
	}
	m.mark(d.ID)
	return nil
}

// AttachDocument implements Store.
func (m *MemoryStore) AttachDocument(ctx context.Context, tenantID, id, uploadID string) error {
	if !ids.IsUUID(uploadID) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.documents[id]
	if !ok || d.TenantID != tenantID {
		return ErrNotFound
	}
	if !d.Pending() {
		return ErrConflict
	}
	d.UploadID = uploadID
	m.documents[id] = d
	return nil
}

// GetDocument implements Store.
func (m *MemoryStore) GetDocument(ctx context.Context, tenantID, id string) (property.Document, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.documents[id]
	if !ok || d.TenantID != tenantID {
		return property.Document{}, nil, ErrNotFound
	}
	return d, bytes.Clone(m.content[id]), nil
}

// ListDocuments implements Store.
func (m *MemoryStore) ListDocuments(ctx context.Context, tenantID string, owner property.OwnerType, ownerID string) ([]property.Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Document
	for _, d := range m.documents {
		if d.TenantID == tenantID && d.OwnerType == owner && d.OwnerID == ownerID {
			out = append(out, d)
		}
	}
	return byOrder(m, out, func(d property.Document) string { return d.ID }, true), nil
}

// assigneeOK reports whether r's assignee, if any, is the tenant's. The
// caller holds m.mu.
func (m *MemoryStore) assigneeOK(r property.Request) bool {
	if r.AssigneeUserID != "" && m.staff[r.AssigneeUserID] != r.TenantID {
		return false
	}
	if r.AssigneeVendorID != "" {
		if v, ok := m.vendors[r.AssigneeVendorID]; !ok || v.TenantID != r.TenantID {
			return false
		}
	}
	return true
}

// AddStaff marks userID as a maintenance tech (or admin) of tenantID, for
// StaffAssignable. The core's users stand behind it in production.
func (m *MemoryStore) AddStaff(tenantID, userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.staff[userID] = tenantID
}

// StaffAssignable implements Store.
func (m *MemoryStore) StaffAssignable(ctx context.Context, tenantID, userID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.staff[userID] == tenantID && tenantID != "", nil
}

// InsertVendor implements Store.
func (m *MemoryStore) InsertVendor(ctx context.Context, v property.Vendor, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.vendors[v.ID]; ok {
		return ErrDuplicate
	}
	m.vendors[v.ID] = v
	m.mark(v.ID)
	return nil
}

// UpdateVendor implements Store.
func (m *MemoryStore) UpdateVendor(ctx context.Context, v property.Vendor) error {
	if err := v.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.vendors[v.ID]
	if !ok || old.TenantID != v.TenantID {
		return ErrNotFound
	}
	v.CreatedAt, v.Synthetic = old.CreatedAt, old.Synthetic
	m.vendors[v.ID] = v
	return nil
}

// GetVendor implements Store.
func (m *MemoryStore) GetVendor(ctx context.Context, tenantID, id string) (property.Vendor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vendors[id]
	if !ok || v.TenantID != tenantID {
		return property.Vendor{}, ErrNotFound
	}
	return v, nil
}

// ListVendors implements Store, by name.
func (m *MemoryStore) ListVendors(ctx context.Context, tenantID string) ([]property.Vendor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Vendor
	for _, v := range m.vendors {
		if v.TenantID == tenantID {
			out = append(out, v)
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

// AddVendorUser marks userID as a vendor-role user of tenantID, for
// AddVendorMember. The core's users stand behind it in production.
func (m *MemoryStore) AddVendorUser(tenantID, userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vendorUser[userID] = tenantID
}

// AddVendorMember implements Store.
func (m *MemoryStore) AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.vendors[vendorID]; !ok || v.TenantID != tenantID || m.vendorUser[userID] != tenantID || tenantID == "" {
		return ErrNotFound
	}
	if _, ok := m.members[userID]; ok {
		return ErrDuplicate
	}
	m.members[userID] = vendorID
	return nil
}

// RemoveVendorMember implements Store.
func (m *MemoryStore) RemoveVendorMember(ctx context.Context, tenantID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.members[userID]; !ok || m.vendorUser[userID] != tenantID {
		return ErrNotFound
	}
	delete(m.members, userID)
	return nil
}

// VendorOf implements Store.
func (m *MemoryStore) VendorOf(ctx context.Context, tenantID, userID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.members[userID]
	if !ok || m.vendorUser[userID] != tenantID {
		return "", ErrNotFound
	}
	return v, nil
}

// ListVendorMembers implements Store.
func (m *MemoryStore) ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for u, v := range m.members {
		if v == vendorID && m.vendorUser[u] == tenantID {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListAssigned implements Store.
func (m *MemoryStore) ListAssigned(ctx context.Context, tenantID string, who Assignee) ([]property.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Request
	for _, r := range m.requests {
		if r.TenantID != tenantID || r.Status == property.Pending || r.Status.Closed() {
			continue
		}
		if who.VendorID != "" && r.AssigneeVendorID == who.VendorID || who.VendorID == "" && who.UserID != "" && r.AssigneeUserID == who.UserID {
			out = append(out, r)
		}
	}
	return byOrder(m, out, func(r property.Request) string { return r.ID }, false), nil
}

// InsertMedia implements Store.
func (m *MemoryStore) InsertMedia(ctx context.Context, x property.Media) error {
	if err := x.Validate(); err != nil {
		return err
	}
	if x.Attached() {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.requests[x.RequestID]; !ok || r.TenantID != x.TenantID {
		return ErrNotFound
	}
	if _, ok := m.media[x.ID]; ok {
		return ErrDuplicate
	}
	m.media[x.ID] = x
	m.mark(x.ID)
	return nil
}

// GetMedia implements Store.
func (m *MemoryStore) GetMedia(ctx context.Context, tenantID, id string) (property.Media, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.media[id]
	if !ok || x.TenantID != tenantID {
		return property.Media{}, ErrNotFound
	}
	return x, nil
}

// AttachMedia implements Store.
func (m *MemoryStore) AttachMedia(ctx context.Context, x property.Media) error {
	if err := x.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.media[x.ID]
	if !ok || old.TenantID != x.TenantID {
		return ErrNotFound
	}
	if old.Attached() || !x.Attached() {
		return ErrConflict
	}
	for _, o := range m.media {
		if o.UploadID == x.UploadID {
			return ErrDuplicate
		}
	}
	old.UploadID, old.SHA256, old.Size, old.ContentType, old.ReceivedAt = x.UploadID, x.SHA256, x.Size, x.ContentType, x.ReceivedAt
	m.media[x.ID] = old
	return nil
}

// ListMedia implements Store.
func (m *MemoryStore) ListMedia(ctx context.Context, tenantID, requestID string) ([]property.Media, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.Media
	for _, x := range m.media {
		if x.TenantID == tenantID && x.RequestID == requestID {
			out = append(out, x)
		}
	}
	return byOrder(m, out, func(x property.Media) string { return x.ID }, false), nil
}

// EraseResident implements Store.
func (m *MemoryStore) EraseResident(ctx context.Context, tenantID string, e Erasure) error {
	r := e.Resident
	if r.TenantID != tenantID || r.ErasedAt == nil || r.Validate() != nil {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.residents[r.ID]
	if !ok || old.TenantID != tenantID {
		return ErrNotFound
	}
	if old.ErasedAt != nil {
		return ErrConflict
	}
	for _, id := range e.DocumentIDs {
		if d, ok := m.documents[id]; !ok || d.TenantID != tenantID {
			return ErrNotFound
		}
	}
	for _, id := range e.MediaIDs {
		if x, ok := m.media[id]; !ok || x.TenantID != tenantID || !x.Attached() {
			return ErrNotFound
		}
	}
	for _, id := range e.RequestIDs {
		if q, ok := m.requests[id]; !ok || q.TenantID != tenantID || q.ResidentID != r.ID {
			return ErrNotFound
		}
	}
	r.CreatedAt, r.Synthetic = old.CreatedAt, old.Synthetic
	m.residents[r.ID] = r
	for _, id := range e.DocumentIDs {
		if d := m.documents[id]; d.ErasedAt == nil {
			m.documents[id] = d.Erase(e.At)
			delete(m.content, id)
		}
	}
	for _, id := range e.MediaIDs {
		x := m.media[id]
		if x.ErasedAt == nil {
			at := e.At
			x.ErasedAt = &at
			m.media[id] = x
		}
	}
	for _, id := range e.RequestIDs {
		q := m.requests[id]
		q.Details = ""
		m.requests[id] = q
	}
	return nil
}

// InsertDepositItem implements Store.
func (m *MemoryStore) InsertDepositItem(ctx context.Context, d property.DepositItem, by string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[d.LeaseID]; !ok || l.TenantID != d.TenantID {
		return ErrNotFound
	}
	if _, ok := m.settled[d.LeaseID]; ok {
		return ErrConflict
	}
	if _, ok := m.deposits[d.ID]; ok {
		return ErrDuplicate
	}
	m.deposits[d.ID] = d
	m.mark(d.ID)
	return nil
}

// GetDepositItem implements Store.
func (m *MemoryStore) GetDepositItem(ctx context.Context, tenantID, id string) (property.DepositItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deposits[id]
	if !ok || d.TenantID != tenantID {
		return property.DepositItem{}, ErrNotFound
	}
	return d, nil
}

// VoidDepositItem implements Store.
func (m *MemoryStore) VoidDepositItem(ctx context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deposits[id]
	switch {
	case !ok || d.TenantID != tenantID:
		return ErrNotFound
	case d.Voided:
		return ErrAlreadyVoided
	}
	if _, ok := m.settled[d.LeaseID]; ok {
		return ErrConflict
	}
	d.Voided = true
	m.deposits[id] = d
	return nil
}

// DepositItems implements Store.
func (m *MemoryStore) DepositItems(ctx context.Context, tenantID, leaseID string) ([]property.DepositItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []property.DepositItem
	for _, d := range m.deposits {
		if d.TenantID == tenantID && d.LeaseID == leaseID {
			out = append(out, d)
		}
	}
	return byOrder(m, out, func(d property.DepositItem) string { return d.ID }, false), nil
}

// DepositSettlement implements Store.
func (m *MemoryStore) DepositSettlement(ctx context.Context, tenantID, leaseID string) (property.DepositSettlement, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.settled[leaseID]
	if !ok || st.TenantID != tenantID {
		return property.DepositSettlement{}, false, nil
	}
	return st, true, nil
}

// SettleDeposit implements Store.
func (m *MemoryStore) SettleDeposit(ctx context.Context, st property.DepositSettlement, adj *property.Charge, by string) error {
	if err := st.Validate(); err != nil {
		return err
	}
	if adj != nil && (adj.Validate() != nil || adj.ID != st.ChargeID || adj.LeaseID != st.LeaseID || adj.TenantID != st.TenantID) {
		return ErrInvalid
	}
	if (adj == nil) != (st.ChargeID == "") {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[st.LeaseID]
	if !ok || l.TenantID != st.TenantID {
		return ErrNotFound
	}
	if _, ok := m.settled[st.LeaseID]; ok || l.Status != property.Ended {
		return ErrConflict
	}
	var held, deductions int64
	for _, c := range m.charges {
		if c.LeaseID == st.LeaseID && c.Kind == property.DepositCharge && !c.Voided {
			held += c.Amount.Cents
		}
	}
	for _, d := range m.deposits {
		if d.LeaseID == st.LeaseID && !d.Voided {
			deductions += d.Amount.Cents
		}
	}
	if held != st.Held.Cents || deductions != st.Deductions.Cents {
		return ErrConflict
	}
	if adj != nil {
		m.charges[adj.ID] = *adj
		m.mark(adj.ID)
	}
	m.settled[st.LeaseID] = st
	return nil
}
