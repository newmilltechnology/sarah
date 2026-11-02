package audit

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

// synthEvent returns a synthetic event numbered i. Every value starts with
// "SYNTH": nothing here is a real tenant, user or record, and the event
// carries ids only, never names or content.
func synthEvent(i int) Event {
	return Event{
		TenantID:    "SYNTH-tenant-1",
		ActorUserID: fmt.Sprintf("SYNTH-user-%d", i),
		Action:      "SYNTH-action.view",
		ObjectType:  "SYNTH-record",
		ObjectID:    fmt.Sprintf("SYNTH-object-%d", i),
		Outcome:     "SYNTH-allow",
		Source:      "SYNTH-desktop",
		At:          time.Date(2026, 11, 1, 9, 0, 0, i*1000, time.UTC),
	}
}

// buildChain returns a valid chain of n synthetic events.
func buildChain(n int) []Event {
	events := make([]Event, 0, n)
	prev := GenesisPrevHash
	for i := 0; i < n; i++ {
		e := synthEvent(i)
		e.PrevHash = prev
		e.Hash = ComputeHash(e)
		prev = e.Hash
		events = append(events, e)
	}
	return events
}

// fieldMutators holds one mutation per Event field. Each changes the field
// to a value different from what synthEvent produced.
var fieldMutators = map[string]func(*Event){
	"TenantID":    func(e *Event) { e.TenantID = "SYNTH-tenant-other" },
	"ActorUserID": func(e *Event) { e.ActorUserID = "SYNTH-user-9999" },
	"Action":      func(e *Event) { e.Action = "SYNTH-action.delete" },
	"ObjectType":  func(e *Event) { e.ObjectType = "SYNTH-order" },
	"ObjectID":    func(e *Event) { e.ObjectID = "SYNTH-object-9999" },
	"Outcome":     func(e *Event) { e.Outcome = "SYNTH-deny" },
	"Source":      func(e *Event) { e.Source = "SYNTH-api" },
	"At":          func(e *Event) { e.At = e.At.Add(time.Second) },
	"PrevHash":    func(e *Event) { e.PrevHash = "1111111111111111111111111111111111111111111111111111111111111111" },
	"Hash":        func(e *Event) { e.Hash = "1111111111111111111111111111111111111111111111111111111111111111" },
}

func TestCanonicalIsDeterministicAndInjective(t *testing.T) {
	base := synthEvent(1)
	base.PrevHash = GenesisPrevHash
	want := Canonical(base)

	again := synthEvent(1)
	again.PrevHash = GenesisPrevHash
	if !bytes.Equal(want, Canonical(again)) {
		t.Fatal("equal events encoded to different bytes")
	}

	for name, mutate := range fieldMutators {
		// Hash is the one field Canonical leaves out by design; Verify
		// catches a changed stored Hash against the recomputed one.
		if name == "Hash" {
			continue
		}
		mutated := synthEvent(1)
		mutated.PrevHash = GenesisPrevHash
		mutate(&mutated)
		if bytes.Equal(want, Canonical(mutated)) {
			t.Errorf("mutating %s did not change the canonical bytes", name)
		}
	}
}

func TestCanonicalEncodesAtAsUTCRFC3339Nanos(t *testing.T) {
	e := synthEvent(1)
	e.At = time.Date(2026, 11, 1, 9, 0, 0, 123456789, time.FixedZone("SYNTH-zone", 2*60*60))
	want := "2026-11-01T07:00:00.123456789Z"
	if !bytes.Contains(Canonical(e), []byte(want)) {
		t.Errorf("canonical bytes do not hold At as UTC RFC 3339 with nanoseconds %q", want)
	}
}

func TestVerifyEmptyChain(t *testing.T) {
	ok, firstBad := Verify(nil)
	if !ok || firstBad != -1 {
		t.Errorf("Verify(nil) = %v, %d; want true, -1", ok, firstBad)
	}
}

func TestVerifyChainOf100(t *testing.T) {
	ok, firstBad := Verify(buildChain(100))
	if !ok {
		t.Errorf("chain of 100 does not verify, first bad event %d", firstBad)
	}
	if firstBad != -1 {
		t.Errorf("firstBad = %d; want -1", firstBad)
	}
}

func TestVerifyDetectsAnyChangedFieldOfEvent37(t *testing.T) {
	for name, mutate := range fieldMutators {
		t.Run(name, func(t *testing.T) {
			events := buildChain(100)
			mutate(&events[37])
			ok, firstBad := Verify(events)
			if ok {
				t.Fatalf("changing %s of event 37 was not detected", name)
			}
			if firstBad != 37 {
				t.Errorf("firstBad = %d; want 37", firstBad)
			}
		})
	}
}

func TestVerifyDetectsDeletedEvent(t *testing.T) {
	without37 := buildChain(100)
	without37 = append(without37[:37:37], without37[38:]...)
	if ok, firstBad := Verify(without37); ok || firstBad != 37 {
		t.Errorf("deleting event 37 gave ok=%v firstBad=%d; want false, 37", ok, firstBad)
	}

	without0 := buildChain(100)[1:]
	if ok, firstBad := Verify(without0); ok || firstBad != 0 {
		t.Errorf("deleting event 0 gave ok=%v firstBad=%d; want false, 0", ok, firstBad)
	}
}

func TestVerifyDetectsReordering(t *testing.T) {
	swapped := buildChain(100)
	swapped[37], swapped[38] = swapped[38], swapped[37]
	if ok, firstBad := Verify(swapped); ok || firstBad != 37 {
		t.Errorf("swapped events 37 and 38 gave ok=%v firstBad=%d; want false, 37", ok, firstBad)
	}

	reversed := buildChain(100)
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	if ok, firstBad := Verify(reversed); ok || firstBad != 0 {
		t.Errorf("reversed chain gave ok=%v firstBad=%d; want false, 0", ok, firstBad)
	}
}
