package audit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRecordLinksChainAndFillsAt(t *testing.T) {
	store := NewMemoryStore()
	w := NewWriter(store)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		e := synthEvent(i)
		e.At = time.Time{}
		if err := w.Record(ctx, e); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	events, err := store.All(ctx, "SYNTH-tenant-1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("All returned %d events; want 3", len(events))
	}
	for i, e := range events {
		if e.At.IsZero() {
			t.Errorf("event %d kept a zero At", i)
		}
		if e.TenantID != "SYNTH-tenant-1" {
			t.Errorf("event %d has TenantID %q", i, e.TenantID)
		}
	}
	if events[0].PrevHash != GenesisPrevHash {
		t.Errorf("first PrevHash = %q; want the 64 zeros", events[0].PrevHash)
	}
	for i := 1; i < len(events); i++ {
		if events[i].PrevHash != events[i-1].Hash {
			t.Errorf("event %d PrevHash does not link to event %d Hash", i, i-1)
		}
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("recorded chain does not verify, first bad event %d", firstBad)
	}
}

func TestRecordKeepsGivenAt(t *testing.T) {
	store := NewMemoryStore()
	w := NewWriter(store)
	ctx := context.Background()

	at := time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC)
	e := synthEvent(0)
	e.At = at
	if err := w.Record(ctx, e); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got, ok, err := store.Last(ctx, "SYNTH-tenant-1")
	if err != nil || !ok {
		t.Fatalf("Last: ok=%v err=%v; want true, nil", ok, err)
	}
	if !got.At.Equal(at) {
		t.Errorf("At = %v; want %v", got.At, at)
	}
}

func TestConcurrentRecordFormsOneChain(t *testing.T) {
	store := NewMemoryStore()
	w := NewWriter(store)
	ctx := context.Background()

	const goroutines = 50
	const perGoroutine = 10
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				e := synthEvent(g*perGoroutine + i)
				e.At = time.Time{}
				if err := w.Record(ctx, e); err != nil {
					t.Errorf("Record: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	events, err := store.All(ctx, "SYNTH-tenant-1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != goroutines*perGoroutine {
		t.Fatalf("All returned %d events; want %d", len(events), goroutines*perGoroutine)
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("concurrent chain does not verify, first bad event %d", firstBad)
	}
}

func TestTenantChainsAreIndependent(t *testing.T) {
	store := NewMemoryStore()
	w := NewWriter(store)
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		a := synthEvent(i)
		a.TenantID = "SYNTH-tenant-a"
		if err := w.Record(ctx, a); err != nil {
			t.Fatalf("Record a: %v", err)
		}
		b := synthEvent(i)
		b.TenantID = "SYNTH-tenant-b"
		if err := w.Record(ctx, b); err != nil {
			t.Fatalf("Record b: %v", err)
		}
	}

	chainA, err := store.All(ctx, "SYNTH-tenant-a")
	if err != nil {
		t.Fatalf("All a: %v", err)
	}
	chainB, err := store.All(ctx, "SYNTH-tenant-b")
	if err != nil {
		t.Fatalf("All b: %v", err)
	}
	if len(chainA) != 5 || len(chainB) != 5 {
		t.Fatalf("chains hold %d and %d events; want 5 and 5", len(chainA), len(chainB))
	}
	for i, e := range chainA {
		if e.TenantID != "SYNTH-tenant-a" {
			t.Errorf("chain a event %d has TenantID %q", i, e.TenantID)
		}
	}
	if ok, firstBad := Verify(chainA); !ok {
		t.Errorf("chain a does not verify, first bad event %d", firstBad)
	}
	if ok, firstBad := Verify(chainB); !ok {
		t.Errorf("chain b does not verify, first bad event %d", firstBad)
	}

	// Appending to one tenant leaves the other tenant's chain alone.
	lastB := chainB[len(chainB)-1]
	next := synthEvent(100)
	next.TenantID = "SYNTH-tenant-a"
	if err := w.Record(ctx, next); err != nil {
		t.Fatalf("Record a: %v", err)
	}
	afterB, err := store.All(ctx, "SYNTH-tenant-b")
	if err != nil {
		t.Fatalf("All b: %v", err)
	}
	if len(afterB) != 5 {
		t.Errorf("chain b holds %d events after chain a grew; want 5", len(afterB))
	}
	if afterB[len(afterB)-1].Hash != lastB.Hash {
		t.Error("chain b last Hash changed while chain a was appended to")
	}
}

func TestMemoryStoreLastEmptyAndAllCopy(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	if _, ok, err := store.Last(ctx, "SYNTH-tenant-missing"); ok || err != nil {
		t.Errorf("Last on empty store = ok %v err %v; want false, nil", ok, err)
	}

	e := synthEvent(0)
	if err := store.Append(ctx, e); err != nil {
		t.Fatalf("Append: %v", err)
	}
	events, err := store.All(ctx, "SYNTH-tenant-1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	events[0].ObjectID = "SYNTH-mutated"
	again, err := store.All(ctx, "SYNTH-tenant-1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if again[0].ObjectID != e.ObjectID {
		t.Error("All returned the store's own slice, not a copy")
	}
}

func TestVerifyRejectsEventWithWrongStoredHash(t *testing.T) {
	events := buildChain(3)
	events[1].Hash = fmt.Sprintf("%064x", 42)
	if ok, firstBad := Verify(events); ok || firstBad != 1 {
		t.Errorf("wrong stored hash gave ok=%v firstBad=%d; want false, 1", ok, firstBad)
	}
}

// TestRecordTruncatesAtToMicrosecondsInUTC guards the precision audit.Store
// implementations on PostgreSQL can keep: timestamptz stores whole
// microseconds, so Record must stamp At in UTC cut to microseconds before
// hashing, or every event read back from PostgreSQL would fail Verify.
func TestRecordTruncatesAtToMicrosecondsInUTC(t *testing.T) {
	store := NewMemoryStore()
	w := NewWriter(store)
	ctx := context.Background()

	zone := time.FixedZone("SYNTH-zone-plus-two", 2*60*60)
	at := time.Date(2026, 11, 1, 11, 0, 0, 123456789, zone)
	first := synthEvent(0)
	first.At = at
	if err := w.Record(ctx, first); err != nil {
		t.Fatalf("Record: %v", err)
	}
	got, ok, err := store.Last(ctx, "SYNTH-tenant-1")
	if err != nil || !ok {
		t.Fatalf("Last: ok=%v err=%v; want true, nil", ok, err)
	}
	want := at.UTC().Truncate(time.Microsecond)
	if !got.At.Equal(want) {
		t.Errorf("At = %v; want the input in UTC cut to microseconds, %v", got.At, want)
	}
	if got.At.Nanosecond()%1000 != 0 {
		t.Errorf("At = %v still has sub-microsecond digits", got.At)
	}
	if got.At.Location() != time.UTC {
		t.Errorf("At is in zone %q; want UTC", got.At.Location())
	}

	second := synthEvent(1)
	second.At = time.Time{}
	if err := w.Record(ctx, second); err != nil {
		t.Fatalf("Record: %v", err)
	}
	got, ok, err = store.Last(ctx, "SYNTH-tenant-1")
	if err != nil || !ok {
		t.Fatalf("Last: ok=%v err=%v; want true, nil", ok, err)
	}
	if got.At.IsZero() {
		t.Error("a zero At was not filled from the clock")
	}
	if got.At.Nanosecond()%1000 != 0 {
		t.Errorf("clock-stamped At = %v has sub-microsecond digits", got.At)
	}
	if got.At.Location() != time.UTC {
		t.Errorf("clock-stamped At is in zone %q; want UTC", got.At.Location())
	}

	events, err := store.All(ctx, "SYNTH-tenant-1")
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("All returned %d events; want 2", len(events))
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("recorded chain does not verify, first bad event %d", firstBad)
	}
}

// noChainStore wraps a MemoryStore but hides AppendChained, so Writer takes
// the Last, hash, Append path. conflicts is how many Appends it refuses with
// ErrChainConflict before letting them through (-1: refuse every one); on
// each refusal it first appends a foreign event, the way a second process
// would, so the writer's PrevHash really is stale.
type noChainStore struct {
	mem       *MemoryStore
	conflicts int
	appends   int
	foreign   int
}

func (s *noChainStore) Last(ctx context.Context, tenantID string) (Event, bool, error) {
	return s.mem.Last(ctx, tenantID)
}

func (s *noChainStore) All(ctx context.Context, tenantID string) ([]Event, error) {
	return s.mem.All(ctx, tenantID)
}

func (s *noChainStore) Append(ctx context.Context, e Event) error {
	s.appends++
	if s.conflicts != 0 {
		if s.conflicts > 0 {
			s.conflicts--
		}
		other := synthEvent(1000 + s.foreign)
		other.TenantID = e.TenantID
		s.foreign++
		if err := s.mem.AppendChained(ctx, []Event{other}); err != nil {
			return err
		}
		return fmt.Errorf("SYNTH store: %w", ErrChainConflict)
	}
	last, ok, _ := s.mem.Last(ctx, e.TenantID)
	want := GenesisPrevHash
	if ok {
		want = last.Hash
	}
	if e.PrevHash != want {
		return ErrChainConflict
	}
	return s.mem.Append(ctx, e)
}

func TestMemoryStoreIsChainStore(t *testing.T) {
	var s Store = NewMemoryStore()
	if _, ok := s.(ChainStore); !ok {
		t.Fatal("MemoryStore does not implement ChainStore")
	}
}

func TestRecordBatchOnMemoryStoreVerifies(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	w := NewWriter(store)
	if err := w.Record(ctx, synthEvent(0)); err != nil {
		t.Fatalf("Record: %v", err)
	}
	batch := []Event{synthEvent(1), synthEvent(2), synthEvent(3)}
	batch[1].At = time.Time{}
	if err := w.RecordBatch(ctx, batch); err != nil {
		t.Fatalf("RecordBatch: %v", err)
	}
	if err := w.Record(ctx, synthEvent(4)); err != nil {
		t.Fatalf("Record: %v", err)
	}
	events, _ := store.All(ctx, "SYNTH-tenant-1")
	if len(events) != 5 {
		t.Fatalf("All returned %d events; want 5", len(events))
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("chain does not verify, first bad event %d", firstBad)
	}
	for i, e := range events {
		if e.At.IsZero() || e.At.Location() != time.UTC || e.At.Nanosecond()%1000 != 0 {
			t.Errorf("event %d At = %v; want a non-zero UTC time in whole microseconds", i, e.At)
		}
	}
}

func TestAppendChainedReplacesGivenHashes(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	in := []Event{synthEvent(0), synthEvent(1)}
	for i := range in {
		in[i].PrevHash = "SYNTH-not-a-hash"
		in[i].Hash = "SYNTH-not-a-hash-either"
	}
	if err := store.AppendChained(ctx, in); err != nil {
		t.Fatalf("AppendChained: %v", err)
	}
	events, _ := store.All(ctx, "SYNTH-tenant-1")
	if len(events) != 2 {
		t.Fatalf("All returned %d events; want 2", len(events))
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("chain does not verify, first bad event %d", firstBad)
	}
	if in[0].Hash != "SYNTH-not-a-hash-either" {
		t.Error("AppendChained changed the caller's slice")
	}
}

func TestMixedTenantsAreRefused(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	a, b := synthEvent(0), synthEvent(1)
	b.TenantID = "SYNTH-tenant-2"
	if err := store.AppendChained(ctx, []Event{a, b}); !errors.Is(err, ErrMixedTenants) {
		t.Fatalf("AppendChained with two tenants = %v; want ErrMixedTenants", err)
	}
	for _, store := range []Store{store, &noChainStore{mem: NewMemoryStore()}} {
		if err := NewWriter(store).RecordBatch(ctx, []Event{a, b}); !errors.Is(err, ErrMixedTenants) {
			t.Fatalf("RecordBatch with two tenants = %v; want ErrMixedTenants", err)
		}
		for _, tenant := range []string{"SYNTH-tenant-1", "SYNTH-tenant-2"} {
			if events, _ := store.All(ctx, tenant); len(events) != 0 {
				t.Errorf("a refused mixed batch wrote %d events for %s", len(events), tenant)
			}
		}
	}
}

func TestEmptyBatchWritesNothing(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if err := store.AppendChained(ctx, nil); err != nil {
		t.Fatalf("AppendChained(nil) = %v; want nil", err)
	}
	if err := NewWriter(store).RecordBatch(ctx, []Event{}); err != nil {
		t.Fatalf("RecordBatch(empty) = %v; want nil", err)
	}
	fake := &noChainStore{mem: NewMemoryStore()}
	if err := NewWriter(fake).RecordBatch(ctx, nil); err != nil {
		t.Fatalf("RecordBatch(nil) without ChainStore = %v; want nil", err)
	}
	if events, _ := store.All(ctx, "SYNTH-tenant-1"); len(events) != 0 {
		t.Errorf("empty batches wrote %d events", len(events))
	}
	if fake.appends != 0 {
		t.Errorf("empty batch called Append %d times", fake.appends)
	}
}

func TestRecordRetriesOneConflict(t *testing.T) {
	ctx := context.Background()
	fake := &noChainStore{mem: NewMemoryStore(), conflicts: 1}
	e := synthEvent(0)
	e.At = time.Time{}
	if err := NewWriter(fake).Record(ctx, e); err != nil {
		t.Fatalf("Record after one conflict = %v; want nil", err)
	}
	events, _ := fake.All(ctx, "SYNTH-tenant-1")
	if len(events) != 2 {
		t.Fatalf("All returned %d events; want the foreign one and ours", len(events))
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("chain does not verify after the retry, first bad event %d", firstBad)
	}
	if fake.appends != 2 {
		t.Errorf("Append was called %d times; want 2", fake.appends)
	}
}

func TestRecordGivesUpAfterThreeTries(t *testing.T) {
	ctx := context.Background()
	fake := &noChainStore{mem: NewMemoryStore(), conflicts: -1}
	err := NewWriter(fake).Record(ctx, synthEvent(0))
	if !errors.Is(err, ErrChainConflict) {
		t.Fatalf("Record against a store that always conflicts = %v; want ErrChainConflict", err)
	}
	if fake.appends != 3 {
		t.Errorf("Append was called %d times; want 3 (one try and two retries)", fake.appends)
	}
}

func TestRecordReturnsOtherErrorsAtOnce(t *testing.T) {
	ctx := context.Background()
	fake := &failingStore{err: errors.New("SYNTH store down")}
	if err := NewWriter(fake).Record(ctx, synthEvent(0)); !errors.Is(err, fake.err) {
		t.Fatalf("Record = %v; want the store's error", err)
	}
	if fake.appends != 1 {
		t.Errorf("Append was called %d times; want 1", fake.appends)
	}
}

func TestRecordBatchWithoutChainStoreRetriesWithoutDuplicates(t *testing.T) {
	ctx := context.Background()
	fake := &noChainStore{mem: NewMemoryStore(), conflicts: 1}
	w := NewWriter(fake)
	batch := []Event{synthEvent(0), synthEvent(1), synthEvent(2)}
	if err := w.RecordBatch(ctx, batch); err != nil {
		t.Fatalf("RecordBatch after one conflict = %v; want nil", err)
	}
	events, _ := fake.All(ctx, "SYNTH-tenant-1")
	if len(events) != 4 {
		t.Fatalf("All returned %d events; want the foreign one and our 3", len(events))
	}
	if ok, firstBad := Verify(events); !ok {
		t.Errorf("chain does not verify, first bad event %d", firstBad)
	}
}

// failingStore refuses every Append with err.
type failingStore struct {
	err     error
	appends int
}

func (s *failingStore) Last(context.Context, string) (Event, bool, error) { return Event{}, false, nil }
func (s *failingStore) All(context.Context, string) ([]Event, error)      { return nil, nil }
func (s *failingStore) Append(context.Context, Event) error {
	s.appends++
	return s.err
}
