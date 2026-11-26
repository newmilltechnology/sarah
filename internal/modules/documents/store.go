package documents

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// Store errors.
var (
	// ErrNotFound is returned for a document that does not exist in the
	// tenant.
	ErrNotFound = errors.New("documents: not found")
	// ErrConflict is returned for a change the document's state does not
	// allow: attaching to a document that has a file or is erased.
	ErrConflict = errors.New("documents: conflict")
	// ErrDuplicate is returned for an id already used.
	ErrDuplicate = errors.New("documents: duplicate")
)

// Store keeps document metadata per tenant. Implementations must be safe
// for concurrent use, scope every call to tenantID, and never delete a row.
type Store interface {
	Insert(ctx context.Context, d Document) error
	Get(ctx context.Context, tenantID, id string) (Document, error) // ErrNotFound
	// List returns every document of one owner, any status, newest first.
	List(ctx context.Context, tenantID, ownerType, ownerID string) ([]Document, error)
	// Attach sets the upload id of a pending, unerased document;
	// ErrConflict otherwise.
	Attach(ctx context.Context, tenantID, id, uploadID string) error
	// Erase sets the title to ErasedTitle, erased_by and erased_at of a
	// document not yet erased; an erased one is left as it is.
	Erase(ctx context.Context, tenantID, id, by string, at time.Time) error
	// EraseByJob is Erase by a system job: erased_by_job names it. An erased
	// document is left as it is; ok reports whether this call erased it.
	EraseByJob(ctx context.Context, tenantID, id, job string, at time.Time) (ok bool, err error)
	// MarkFileErased records that an erased document's file bytes are gone;
	// a document already marked is left as it is.
	MarkFileErased(ctx context.Context, tenantID, id string, at time.Time) error
}

// MemoryStore is a Store in memory, for tests.
type MemoryStore struct {
	mu   sync.Mutex
	docs map[string]Document
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{docs: map[string]Document{}} }

// Insert implements Store.
func (m *MemoryStore) Insert(ctx context.Context, d Document) error {
	if err := d.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.docs[d.ID]; dup {
		return ErrDuplicate
	}
	m.docs[d.ID] = d
	return nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, tenantID, id string) (Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok || d.TenantID != tenantID {
		return Document{}, ErrNotFound
	}
	return d, nil
}

// List implements Store.
func (m *MemoryStore) List(ctx context.Context, tenantID, ownerType, ownerID string) ([]Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Document
	for _, d := range m.docs {
		if d.TenantID == tenantID && d.OwnerType == ownerType && d.OwnerID == ownerID {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Attach implements Store.
func (m *MemoryStore) Attach(ctx context.Context, tenantID, id, uploadID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok || d.TenantID != tenantID {
		return ErrNotFound
	}
	if d.Status() != Pending {
		return ErrConflict
	}
	d.UploadID = uploadID
	m.docs[id] = d
	return nil
}

// Erase implements Store.
func (m *MemoryStore) Erase(ctx context.Context, tenantID, id, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok || d.TenantID != tenantID {
		return ErrNotFound
	}
	if d.ErasedAt != nil {
		return nil
	}
	t := at.UTC()
	d.Title, d.ErasedBy, d.ErasedAt = ErasedTitle, by, &t
	m.docs[id] = d
	return nil
}

// EraseByJob implements Store.
func (m *MemoryStore) EraseByJob(ctx context.Context, tenantID, id, job string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok || d.TenantID != tenantID {
		return false, ErrNotFound
	}
	if d.ErasedAt != nil {
		return false, nil
	}
	t := at.UTC()
	d.Title, d.ErasedByJob, d.ErasedAt = ErasedTitle, job, &t
	if err := d.Validate(); err != nil {
		return false, err
	}
	m.docs[id] = d
	return true, nil
}

// MarkFileErased implements Store.
func (m *MemoryStore) MarkFileErased(ctx context.Context, tenantID, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok || d.TenantID != tenantID {
		return ErrNotFound
	}
	if d.ErasedAt == nil || d.UploadID == "" {
		return ErrConflict
	}
	if d.FileErasedAt != nil {
		return nil
	}
	t := at.UTC()
	d.FileErasedAt = &t
	m.docs[id] = d
	return nil
}
