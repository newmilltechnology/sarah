package audit

import (
	"context"
	"errors"
	"sort"
	"sync"
)

// relayBatch is how many pending events one Relay.Run delivers at most.
const relayBatch = 100

// PendingEvent is an audit event saved with the change it records, not yet
// in the tenant's hash chain. ActivatesMember, when set, is the care-team
// membership that becomes active once the event is in the chain (Nicky,
// 2026-11-19: no access change without its record).
type PendingEvent struct {
	ID              int64
	Event           Event
	ActivatesMember string
}

// Outbox holds pending audit events and moves them into the chain.
type Outbox interface {
	// Pending returns up to limit of tenantID's undelivered events, oldest
	// id first.
	Pending(ctx context.Context, tenantID string, limit int) ([]PendingEvent, error)
	// Deliver chains the named pending events of tenantID, oldest id first,
	// all or none, under the same lock the chain is appended under. Ids
	// already delivered or belonging to another tenant are skipped. For each
	// delivered event with ActivatesMember, that membership becomes active
	// at the event's At. It returns how many it delivered.
	Deliver(ctx context.Context, tenantID string, ids []int64) (int, error)
}

// Relay moves pending events from an Outbox into the chain.
type Relay struct {
	outbox Outbox
}

// NewRelay returns a Relay over o.
func NewRelay(o Outbox) *Relay { return &Relay{outbox: o} }

// Run delivers up to 100 of tenantID's pending events and returns how many
// it delivered.
func (r *Relay) Run(ctx context.Context, tenantID string) (int, error) {
	if r == nil || r.outbox == nil {
		return 0, errors.New("audit: relay has no outbox")
	}
	pending, err := r.outbox.Pending(ctx, tenantID, relayBatch)
	if err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, nil
	}
	idList := make([]int64, len(pending))
	for i, p := range pending {
		idList[i] = p.ID
	}
	return r.outbox.Deliver(ctx, tenantID, idList)
}

// MemoryOutbox is an Outbox in memory, for tests: pending events and a
// MemoryStore chain under one mutex. Activations are reported to OnActivate
// when it is set.
type MemoryOutbox struct {
	mu        sync.Mutex
	nextID    int64
	pending   []PendingEvent
	delivered map[int64]bool
	chain     *MemoryStore
	// OnActivate, when set, is called under the outbox's mutex for each
	// delivered event that activates a membership.
	OnActivate func(tenantID, memberID string, e Event)
}

var _ Outbox = (*MemoryOutbox)(nil)

// NewMemoryOutbox returns an empty MemoryOutbox delivering into chain.
func NewMemoryOutbox(chain *MemoryStore) *MemoryOutbox {
	return &MemoryOutbox{chain: chain, delivered: make(map[int64]bool)}
}

// Enqueue saves e as pending and returns its id. At is stamped as
// Writer.Record stamps it.
func (o *MemoryOutbox) Enqueue(e Event, activatesMember string) int64 {
	stampAt(&e)
	e.PrevHash, e.Hash = "", ""
	o.mu.Lock()
	defer o.mu.Unlock()
	o.nextID++
	o.pending = append(o.pending, PendingEvent{ID: o.nextID, Event: e, ActivatesMember: activatesMember})
	return o.nextID
}

// Pending implements Outbox.
func (o *MemoryOutbox) Pending(ctx context.Context, tenantID string, limit int) ([]PendingEvent, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []PendingEvent
	for _, p := range o.pending {
		if limit > 0 && len(out) >= limit {
			break
		}
		if p.Event.TenantID == tenantID && !o.delivered[p.ID] {
			out = append(out, p)
		}
	}
	return out, nil
}

// Deliver implements Outbox.
func (o *MemoryOutbox) Deliver(ctx context.Context, tenantID string, idList []int64) (int, error) {
	want := make(map[int64]bool, len(idList))
	for _, id := range idList {
		want[id] = true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var batch []PendingEvent
	for _, p := range o.pending {
		if want[p.ID] && p.Event.TenantID == tenantID && !o.delivered[p.ID] {
			batch = append(batch, p)
		}
	}
	if len(batch) == 0 {
		return 0, nil
	}
	sort.Slice(batch, func(i, j int) bool { return batch[i].ID < batch[j].ID })
	events := make([]Event, len(batch))
	for i, p := range batch {
		events[i] = p.Event
	}
	if err := o.chain.AppendChained(ctx, events); err != nil {
		return 0, err
	}
	for _, p := range batch {
		o.delivered[p.ID] = true
		if p.ActivatesMember != "" && o.OnActivate != nil {
			o.OnActivate(tenantID, p.ActivatesMember, p.Event)
		}
	}
	return len(batch), nil
}
