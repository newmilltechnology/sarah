package visitpg

import (
	"context"
	"errors"
	"testing"
)

func TestNewRefusesNilPool(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrMissingPool) {
		t.Fatalf("got %v", err)
	}
}

// Malformed ids are not found and never reach the database (the nil-pool
// store would panic if they did).
func TestBadIDsNeverReachTheDatabase(t *testing.T) {
	s := &Store{}
	ctx := context.Background()
	if _, ok, err := s.GetVisit(ctx, "x", "y"); ok || err != nil {
		t.Fatal("GetVisit")
	}
	if _, ok, err := s.LiveVisit(ctx, "x", "y"); ok || err != nil {
		t.Fatal("LiveVisit")
	}
	if _, ok, err := s.TokenByHash(ctx, "x", [32]byte{}); ok || err != nil {
		t.Fatal("TokenByHash")
	}
	if ok, err := s.UseToken(ctx, "x", "y", testNow()); ok || err != nil {
		t.Fatal("UseToken")
	}
}

func TestDBErrorHoldsNoValue(t *testing.T) {
	e := fixed("create visit", errors.New("SYNTH secret detail"))
	if e.Error() != "visitpg: create visit" {
		t.Fatalf("got %q", e.Error())
	}
}
