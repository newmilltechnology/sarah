package portal_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
)

// fakeBooker books into a map; err, when set, is what Book returns. onBook
// runs inside Book, to race a decision against it.
type fakeBooker struct {
	mu        sync.Mutex
	err       error
	booked    map[string]string // appointment id -> customer id
	cancelled []string
	onBook    func()
}

func (f *fakeBooker) Book(_ context.Context, _ authz.Actor, _ portal.BookingRequest, customerID, apptID string) error {
	if f.onBook != nil {
		f.onBook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.booked[apptID] = customerID
	return nil
}

func (f *fakeBooker) Cancel(_ context.Context, _ authz.Actor, apptID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, apptID)
	return nil
}

func confirmEnv(t *testing.T) (*env, *portal.Service, *fakeBooker, portal.BookingRequest) {
	t.Helper()
	e := newEnv(t)
	setVal(t, e.set, e.tenant, portal.SettingSelfBooking, "true")
	fb := &fakeBooker{booked: map[string]string{}}
	svc, err := portal.NewService(portal.Config{Store: e.store, BirthDates: portalfixtures.BirthDates{}, Gate: e.gate,
		Writer: audit.NewWriter(e.chain), Clock: e.clock.Now, Settings: e.set, Booker: fb})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.RequestBooking(context.Background(), e.tenant, booking(e))
	if err != nil {
		t.Fatal(err)
	}
	return e, svc, fb, b
}

func TestConfirmBooks(t *testing.T) {
	e, svc, fb, b := confirmEnv(t)
	ctx := context.Background()
	got, err := svc.ConfirmBooking(ctx, e.staff, b.ID, e.client)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != portal.StatusConfirmed || got.AppointmentID == "" || fb.booked[got.AppointmentID] != e.client {
		t.Fatal("not booked")
	}
	stored, _ := e.store.BookingRequestByID(ctx, e.tenant, b.ID)
	if stored.AppointmentID != got.AppointmentID || stored.DecidedBy != e.staff.UserID {
		t.Fatal("decision not stored")
	}
	if _, err := svc.ConfirmBooking(ctx, e.staff, b.ID, e.client); err != portal.ErrConflict {
		t.Fatalf("confirmed twice: %v", err)
	}
	if len(fb.booked) != 1 {
		t.Fatal("booked twice")
	}
}

func TestConfirmSlotTakenStaysPending(t *testing.T) {
	e, svc, fb, b := confirmEnv(t)
	ctx := context.Background()
	fb.err = portal.ErrConflict
	if _, err := svc.ConfirmBooking(ctx, e.staff, b.ID, e.client); err != portal.ErrConflict {
		t.Fatalf("slot taken: %v", err)
	}
	stored, _ := e.store.BookingRequestByID(ctx, e.tenant, b.ID)
	if stored.Status != portal.StatusPending {
		t.Fatal("request left pending state")
	}
	if o := e.outcomes(e.tenant, portal.AuditBookingDecided); count(o, portal.OutcomeSlotTaken) != 1 {
		t.Fatalf("audit %v", o)
	}
	// The business can still decline it.
	if err := svc.DeclineBooking(ctx, e.staff, b.ID); err != nil {
		t.Fatal(err)
	}
	fb.err = portal.ErrBadRequest
	_, svc2, fb2, b2 := confirmEnv(t)
	fb2.err = portal.ErrBadRequest
	if _, err := svc2.ConfirmBooking(ctx, e.staff, b2.ID, e.client); err == nil {
		t.Fatal("unbookable customer confirmed")
	}
	fb2.err = errors.New("SYNTH down")
	if _, err := svc2.ConfirmBooking(ctx, e.staff, b2.ID, e.client); err == nil {
		t.Fatal("failing booker confirmed")
	}
}

func TestConfirmRaceUndoesTheBooking(t *testing.T) {
	e, svc, fb, b := confirmEnv(t)
	ctx := context.Background()
	// Someone declines the request while the appointment is being booked.
	fb.onBook = func() {
		if err := svc.DeclineBooking(ctx, e.staff, b.ID); err != nil {
			t.Errorf("parallel decline: %v", err)
		}
	}
	if _, err := svc.ConfirmBooking(ctx, e.staff, b.ID, e.client); err != portal.ErrConflict {
		t.Fatalf("raced confirm: %v", err)
	}
	if len(fb.cancelled) != 1 || fb.booked[fb.cancelled[0]] == "" {
		t.Fatal("the raced appointment was not cancelled")
	}
}

func TestConfirmDenials(t *testing.T) {
	e, svc, _, b := confirmEnv(t)
	ctx := context.Background()
	if _, err := svc.ConfirmBooking(ctx, e.staff, b.ID, "SYNTH-not-a-uuid"); !errors.Is(err, portal.ErrBadRequest) {
		t.Fatalf("bad customer: %v", err)
	}
	e.gate.allow[portal.OpDecideBooking] = false
	if _, err := svc.ConfirmBooking(ctx, e.staff, b.ID, e.client); err != portal.ErrForbidden {
		t.Fatalf("gate: %v", err)
	}
	// No booker: every confirmation is refused.
	e.gate.allow[portal.OpDecideBooking] = true
	if _, err := e.svc.ConfirmBooking(ctx, e.staff, b.ID, e.client); err != portal.ErrForbidden {
		t.Fatalf("no booker: %v", err)
	}
}
