package pgstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
)

func TestOutboxRefusesBadInputBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	s := New(pool)
	if _, err := s.Pending(ctx, "SYNTH-not-a-uuid", 10); !errors.Is(err, ErrInvalidTenantID) {
		t.Errorf("Pending bad tenant = %v; want ErrInvalidTenantID", err)
	}
	if _, err := s.Pending(ctx, "8d8d8d8d-0000-4000-8000-000000000001", 0); !errors.Is(err, ErrInvalidLimit) {
		t.Errorf("Pending limit 0 = %v; want ErrInvalidLimit", err)
	}
	if _, err := s.Deliver(ctx, "8D8D8D8D-0000-4000-8000-000000000001", []int64{1}); !errors.Is(err, ErrInvalidTenantID) {
		t.Errorf("Deliver upper-case tenant = %v; want ErrInvalidTenantID", err)
	}
	if n, err := s.Deliver(ctx, "8d8d8d8d-0000-4000-8000-000000000001", nil); err != nil || n != 0 {
		t.Errorf("Deliver of no ids = %d, %v; want 0 and no query", n, err)
	}
	if pool.began != 0 {
		t.Errorf("refused calls opened %d transactions; want none", pool.began)
	}
}

func TestCheckOutboxEvent(t *testing.T) {
	good := audit.Event{TenantID: "8d8d8d8d-0000-4000-8000-000000000001", Action: "SYNTH", ObjectType: "SYNTH",
		Outcome: "allowed", At: time.Date(2026, 11, 19, 9, 0, 0, 1000, time.UTC)}
	if _, _, err := CheckOutboxEvent(good); err != nil {
		t.Fatalf("CheckOutboxEvent(good) = %v", err)
	}
	bad := map[string]func(e audit.Event) audit.Event{
		"tenant":      func(e audit.Event) audit.Event { e.TenantID = "SYNTH"; return e },
		"actor":       func(e audit.Event) audit.Event { e.ActorUserID = "SYNTH"; return e },
		"zero time":   func(e audit.Event) audit.Event { e.At = time.Time{}; return e },
		"nanoseconds": func(e audit.Event) audit.Event { e.At = e.At.Add(1); return e },
	}
	for name, f := range bad {
		if _, _, err := CheckOutboxEvent(f(good)); err == nil {
			t.Errorf("CheckOutboxEvent with a bad %s succeeded", name)
		}
	}
}
