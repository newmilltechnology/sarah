package taskssvc

import (
	"context"
	"sort"
	"sync"
	"time"

	"newmill-platform/internal/modules/tasks"
)

// MemoryStore is an in-memory Store for tests and the module's own checks.
// Staff and vendor users are declared with AddUser.
type MemoryStore struct {
	mu       sync.Mutex
	items    map[string]tasks.Item
	comments []tasks.Comment
	vendors  map[string]tasks.Vendor
	members  []member
	users    map[string]memUser // user id -> user
}

type member struct {
	tenantID, vendorID, userID string
	removed                    bool
}

type memUser struct {
	tenantID string
	vendor   bool
	disabled bool
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]tasks.Item{}, vendors: map[string]tasks.Vendor{}, users: map[string]memUser{}}
}

// AddUser declares a user of a tenant: a vendor-role user when vendor.
func (m *MemoryStore) AddUser(tenantID, userID string, vendor, disabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users[userID] = memUser{tenantID: tenantID, vendor: vendor, disabled: disabled}
}

func (m *MemoryStore) assigneeOK(it tasks.Item) bool {
	if it.AssigneeVendorID != "" {
		v, ok := m.vendors[it.AssigneeVendorID]
		return ok && v.TenantID == it.TenantID
	}
	if it.AssigneeUserID != "" {
		u, ok := m.users[it.AssigneeUserID]
		return ok && u.tenantID == it.TenantID
	}
	return true
}

// InsertItem implements Store.
func (m *MemoryStore) InsertItem(ctx context.Context, it tasks.Item) error {
	if err := it.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.items[it.ID]; dup {
		return ErrDuplicate
	}
	if !m.assigneeOK(it) {
		return ErrNotFound
	}
	m.items[it.ID] = it
	return nil
}

// GetItem implements Store.
func (m *MemoryStore) GetItem(ctx context.Context, tenantID, id string) (tasks.Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok || it.TenantID != tenantID {
		return tasks.Item{}, ErrNotFound
	}
	return it, nil
}

// UpdateItem implements Store.
func (m *MemoryStore) UpdateItem(ctx context.Context, it tasks.Item, from tasks.Status) error {
	if err := it.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.items[it.ID]
	if !ok || cur.TenantID != it.TenantID {
		return ErrNotFound
	}
	if cur.Status != from {
		return ErrConflict
	}
	if !m.assigneeOK(it) {
		return ErrNotFound
	}
	cur.Status, cur.ScheduledFor, cur.ClosedAt, cur.Priority, cur.Details, cur.DueAt = it.Status, it.ScheduledFor, it.ClosedAt, it.Priority, it.Details, it.DueAt
	cur.AssigneeUserID, cur.AssigneeVendorID, cur.DeclineReason, cur.UpdatedAt = it.AssigneeUserID, it.AssigneeVendorID, it.DeclineReason, it.UpdatedAt
	m.items[it.ID] = cur
	return nil
}

func matches(it tasks.Item, f Filter) bool {
	switch {
	case f.OwnerType != "" && it.OwnerType != f.OwnerType,
		f.OwnerID != "" && it.OwnerID != f.OwnerID,
		f.OpenOnly && it.Status.Final(),
		f.AssigneeUserID != "" && it.AssigneeUserID != f.AssigneeUserID,
		f.AssigneeVendorID != "" && it.AssigneeVendorID != f.AssigneeVendorID,
		f.Requester != (tasks.Requester{}) && it.Requester != f.Requester,
		f.DueBefore != nil && (it.DueAt == nil || !it.DueAt.Before(*f.DueBefore)):
		return false
	}
	if len(f.Statuses) == 0 {
		return true
	}
	for _, s := range f.Statuses {
		if it.Status == s {
			return true
		}
	}
	return false
}

// ListItems implements Store.
func (m *MemoryStore) ListItems(ctx context.Context, tenantID string, f Filter) ([]tasks.Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tasks.Item
	for _, it := range m.items {
		if it.TenantID == tenantID && matches(it, f) {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt) != f.OldestFirst
		}
		return (a.ID > b.ID) != f.OldestFirst
	})
	limit := f.Limit
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// StaffAssignable implements Store.
func (m *MemoryStore) StaffAssignable(ctx context.Context, tenantID, userID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	return ok && u.tenantID == tenantID && !u.vendor && !u.disabled, nil
}

// InsertComment implements Store.
func (m *MemoryStore) InsertComment(ctx context.Context, c tasks.Comment) error {
	if err := c.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[c.ItemID]
	if !ok || it.TenantID != c.TenantID {
		return ErrNotFound
	}
	m.comments = append(m.comments, c)
	return nil
}

// ListComments implements Store.
func (m *MemoryStore) ListComments(ctx context.Context, tenantID, itemID string, sharedOnly bool) ([]tasks.Comment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tasks.Comment
	for _, c := range m.comments {
		if c.TenantID == tenantID && c.ItemID == itemID && (!sharedOnly || c.Shared) {
			out = append(out, c)
		}
	}
	return out, nil
}

// InsertVendor implements Store.
func (m *MemoryStore) InsertVendor(ctx context.Context, v tasks.Vendor, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.vendors[v.ID]; dup {
		return ErrDuplicate
	}
	m.vendors[v.ID] = v
	return nil
}

// UpdateVendor implements Store.
func (m *MemoryStore) UpdateVendor(ctx context.Context, v tasks.Vendor) error {
	if err := v.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.vendors[v.ID]
	if !ok || cur.TenantID != v.TenantID {
		return ErrNotFound
	}
	cur.Name, cur.Trade, cur.Phone, cur.Email, cur.Archived = v.Name, v.Trade, v.Phone, v.Email, v.Archived
	m.vendors[v.ID] = cur
	return nil
}

// GetVendor implements Store.
func (m *MemoryStore) GetVendor(ctx context.Context, tenantID, id string) (tasks.Vendor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vendors[id]
	if !ok || v.TenantID != tenantID {
		return tasks.Vendor{}, ErrNotFound
	}
	return v, nil
}

// ListVendors implements Store.
func (m *MemoryStore) ListVendors(ctx context.Context, tenantID string) ([]tasks.Vendor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tasks.Vendor
	for _, v := range m.vendors {
		if v.TenantID == tenantID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || out[i].Name == out[j].Name && out[i].ID < out[j].ID
	})
	return out, nil
}

// AddVendorMember implements Store.
func (m *MemoryStore) AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if v, vok := m.vendors[vendorID]; !ok || !vok || v.TenantID != tenantID || u.tenantID != tenantID || !u.vendor || u.disabled {
		return ErrNotFound
	}
	for _, mb := range m.members {
		if mb.tenantID == tenantID && mb.userID == userID && !mb.removed {
			return ErrDuplicate
		}
	}
	m.members = append(m.members, member{tenantID: tenantID, vendorID: vendorID, userID: userID})
	return nil
}

// RemoveVendorMember implements Store.
func (m *MemoryStore) RemoveVendorMember(ctx context.Context, tenantID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, mb := range m.members {
		if mb.tenantID == tenantID && mb.userID == userID && !mb.removed {
			m.members[i].removed = true
			return nil
		}
	}
	return ErrNotFound
}

// VendorOf implements Store.
func (m *MemoryStore) VendorOf(ctx context.Context, tenantID, userID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, mb := range m.members {
		if mb.tenantID == tenantID && mb.userID == userID && !mb.removed {
			return mb.vendorID, nil
		}
	}
	return "", ErrNotFound
}

// ListVendorMembers implements Store.
func (m *MemoryStore) ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, mb := range m.members {
		if mb.tenantID == tenantID && mb.vendorID == vendorID && !mb.removed {
			out = append(out, mb.userID)
		}
	}
	sort.Strings(out)
	return out, nil
}

// EraseRequester implements Store.
func (m *MemoryStore) EraseRequester(ctx context.Context, tenantID string, r tasks.Requester, at time.Time) (int, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items, comments := 0, 0
	for id, it := range m.items {
		if it.TenantID == tenantID && it.Requester == r {
			it.Requester = tasks.Requester{}
			m.items[id] = it
			items++
		}
	}
	for i, c := range m.comments {
		if c.TenantID == tenantID && c.AuthorRequester == r && c.ErasedAt == nil {
			t := at
			m.comments[i].Body, m.comments[i].ErasedAt = tasks.ErasedBody, &t
			comments++
		}
	}
	return items, comments, nil
}
