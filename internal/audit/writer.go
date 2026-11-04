package audit

import (
	"context"
	"sync"
	"time"
)

// Writer appends events to a Store as one unbroken hash chain per tenant.
// It is safe for concurrent use: Record calls for one tenant are serialized,
// so each event takes the PrevHash of the event before it and the chain
// stays a single line even under heavy concurrency. Tenants do not block
// each other.
type Writer struct {
	store Store

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewWriter returns a Writer that appends to store.
func NewWriter(store Store) *Writer {
	return &Writer{store: store, locks: make(map[string]*sync.Mutex)}
}

// tenantLock returns the lock that serializes Record for one tenant.
func (w *Writer) tenantLock(tenantID string) *sync.Mutex {
	w.mu.Lock()
	defer w.mu.Unlock()
	lock, ok := w.locks[tenantID]
	if !ok {
		lock = &sync.Mutex{}
		w.locks[tenantID] = lock
	}
	return lock
}

// Record fills e into the chain of e.TenantID. It sets At to the current
// time when At is zero, takes PrevHash from the last event of that tenant
// (GenesisPrevHash for the first event), computes Hash, and appends. Any
// PrevHash passed in is replaced by the chain's own value.
func (w *Writer) Record(ctx context.Context, e Event) error {
	lock := w.tenantLock(e.TenantID)
	lock.Lock()
	defer lock.Unlock()

	if e.At.IsZero() {
		e.At = time.Now()
	}
	// PostgreSQL timestamptz keeps whole microseconds. A clock-stamped At
	// has nanoseconds, so the database would return a different instant than
	// the one hashed here and every such event read back would fail Verify.
	// Stamp At at the precision storage keeps, in UTC, before hashing.
	e.At = e.At.UTC().Truncate(time.Microsecond)
	last, ok, err := w.store.Last(ctx, e.TenantID)
	if err != nil {
		return err
	}
	if ok {
		e.PrevHash = last.Hash
	} else {
		e.PrevHash = GenesisPrevHash
	}
	e.Hash = ComputeHash(e)
	return w.store.Append(ctx, e)
}
