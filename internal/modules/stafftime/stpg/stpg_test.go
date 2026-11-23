package stpg

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/stafftime"
)

// Ids are checked before any query, so a nil pool is never reached.
func TestBadIDsRefusedBeforeQuery(t *testing.T) {
	s := New(nil, true)
	ctx := context.Background()
	if _, err := s.OpenPunch(ctx, "SYNTH", "SYNTH"); !errors.Is(err, ErrBadID) {
		t.Fatalf("open punch: %v", err)
	}
	if _, err := s.GetPunch(ctx, "SYNTH", "SYNTH"); !errors.Is(err, stafftime.ErrNotFound) {
		t.Fatalf("get punch: %v", err)
	}
	if _, err := s.GetExport(ctx, "SYNTH", "SYNTH"); !errors.Is(err, stafftime.ErrNotFound) {
		t.Fatalf("get export: %v", err)
	}
	if err := s.InsertPunch(ctx, stafftime.Punch{ID: "SYNTH"}, audit.Event{}); !errors.Is(err, ErrBadID) {
		t.Fatalf("insert punch: %v", err)
	}
	if err := s.ClosePunch(ctx, "SYNTH", "SYNTH", time.Now(), "", audit.Event{}); !errors.Is(err, ErrBadID) {
		t.Fatalf("close punch: %v", err)
	}
	if _, err := s.Punches(ctx, "SYNTH", "", time.Now(), time.Now()); !errors.Is(err, ErrBadID) {
		t.Fatalf("punches: %v", err)
	}
	if err := s.PutPerson(ctx, "SYNTH", "SYNTH", "", audit.Event{}); !errors.Is(err, ErrBadID) {
		t.Fatalf("person: %v", err)
	}
}
