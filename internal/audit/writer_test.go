package audit

import (
	"context"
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
