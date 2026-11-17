package audit

import (
	"context"
	"errors"
	"sync"
	"time"
)

// maxConflictRetries is how many times Record and RecordBatch rebuild and
// append again after a store without ChainStore returns ErrChainConflict.
const maxConflictRetries = 2

// Writer appends events to a Store as one unbroken hash chain per tenant.
// It is safe for concurrent use: Record calls for one tenant are serialized,
// so each event takes the PrevHash of the event before it and the chain
// stays a single line even under heavy concurrency. Tenants do not block
// each other.
//
// When the store implements ChainStore, the store reads the chain's head and
// computes the hashes under its own lock, so two writers in two processes
// cannot race for the head. Otherwise the Writer reads Last, hashes and
// appends, and on ErrChainConflict reads Last again and retries, at most
// maxConflictRetries times.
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

// stampAt sets At to the current time when it is zero, then to UTC cut to
// whole microseconds. PostgreSQL timestamptz keeps whole microseconds; a
// clock-stamped At has nanoseconds, so the database would return a different
// instant than the one hashed and every such event read back would fail
// Verify. At is stamped once, before any try, and never changed between tries.
func stampAt(e *Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC().Truncate(time.Microsecond)
}

// Record fills e into the chain of e.TenantID. It sets At to the current
// time when At is zero, takes PrevHash from the last event of that tenant
// (GenesisPrevHash for the first event), computes Hash, and appends. Any
// PrevHash or Hash passed in is replaced by the chain's own value.
func (w *Writer) Record(ctx context.Context, e Event) error {
	return w.RecordBatch(ctx, []Event{e})
}

// RecordBatch fills events, all for one tenant, into that tenant's chain in
// order, all through one call to the store when it implements ChainStore.
// Events for more than one tenant return ErrMixedTenants and nothing is
// written; an empty batch is a no-op. At is stamped as Record stamps it.
func (w *Writer) RecordBatch(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	if !sameTenant(events) {
		return ErrMixedTenants
	}
	batch := make([]Event, len(events))
	copy(batch, events)
	for i := range batch {
		stampAt(&batch[i])
	}

	lock := w.tenantLock(batch[0].TenantID)
	lock.Lock()
	defer lock.Unlock()

	if cs, ok := w.store.(ChainStore); ok {
		return cs.AppendChained(ctx, batch)
	}

	// A conflict rebuilds every event not yet written; events a try already
	// appended stay in the chain and are not written twice.
	var err error
	for try := 0; try <= maxConflictRetries; try++ {
		var n int
		n, err = w.appendFromLast(ctx, batch)
		batch = batch[n:]
		if err == nil || !errors.Is(err, ErrChainConflict) {
			return err
		}
	}
	return err
}

// appendFromLast chains batch onto the tenant's last event and appends it
// one event at a time. It stops at the first error and returns how many
// events were appended.
func (w *Writer) appendFromLast(ctx context.Context, batch []Event) (int, error) {
	last, ok, err := w.store.Last(ctx, batch[0].TenantID)
	if err != nil {
		return 0, err
	}
	head := GenesisPrevHash
	if ok {
		head = last.Hash
	}
	chainOnto(head, batch)
	for i := range batch {
		if err := w.store.Append(ctx, batch[i]); err != nil {
			return i, err
		}
	}
	return len(batch), nil
}
