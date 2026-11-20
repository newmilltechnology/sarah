package portalpg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
)

// failPool fails the test if Begin is ever called: bad input must be refused
// before any query.
type failPool struct{ t *testing.T }

func (p failPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.t.Fatal("portalpg test: the pool must not be called")
	return nil, errors.New("unreachable")
}

func key32() []byte { return make([]byte, 32) }

func TestNewRequiresPoolAndKey(t *testing.T) {
	if _, err := New(nil, key32()); err == nil {
		t.Fatal("nil pool accepted")
	}
	if _, err := New(failPool{t}, make([]byte, 31)); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := New(failPool{t}, key32()); err != nil {
		t.Fatal(err)
	}
}

func TestBadInputNeverQueries(t *testing.T) {
	s, _ := New(failPool{t}, key32())
	ctx := context.Background()
	id := portalfixtures.NewID()
	now := time.Now()
	errs := []error{
		s.InsertLink(ctx, portal.Link{}),
		func() error { _, err := s.LinkByTokenHash(ctx, "x", make([]byte, 32)); return err }(),
		func() error { _, err := s.LinkByTokenHash(ctx, id, make([]byte, 3)); return err }(),
		func() error { _, err := s.LinkByID(ctx, id, "x"); return err }(),
		func() error { _, _, err := s.RecordFailedCheck(ctx, id, id, now, 0); return err }(),
		s.UseLink(ctx, "x", id, now),
		s.RevokeLink(ctx, id, "x", now),
		s.InsertForm(ctx, portal.Form{}),
		func() error { _, err := s.FormByID(ctx, id, "x"); return err }(),
		s.Submit(ctx, portal.Submission{}),
		func() error { _, err := s.SubmissionByID(ctx, "x", id); return err }(),
		func() error { _, err := s.SubmissionsForClient(ctx, id, "x"); return err }(),
		s.InsertBookingRequest(ctx, portal.BookingRequest{}),
		func() error { _, err := s.BookingRequestByID(ctx, id, "x"); return err }(),
		func() error { _, err := s.BookingRequests(ctx, id, "bogus"); return err }(),
		s.DecideBookingRequest(ctx, id, id, portal.StatusConfirmed, "x", id, now),
		s.DecideBookingRequest(ctx, id, id, portal.StatusConfirmed, id, "", now),
		s.DecideBookingRequest(ctx, id, id, portal.StatusDeclined, id, id, now),
	}
	for i, err := range errs {
		if !errors.Is(err, portal.ErrInvalid) {
			t.Errorf("call %d: %v", i, err)
		}
	}
	if err := s.DecideBookingRequest(ctx, id, id, portal.StatusPending, id, "", now); !errors.Is(err, portal.ErrBadTransition) {
		t.Errorf("decide to pending: %v", err)
	}
}
