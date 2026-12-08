package classes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/customerweb"
	cls "newmill-platform/internal/modules/classes"
)

const (
	synthTenant = "6f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	synthParent = "7f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
	synthChild  = "8f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f"
)

type fakeBooker struct {
	asked   string
	booked  string
	bookErr error
}

func (f *fakeBooker) OpeningsFor(_ context.Context, _ cls.Customer, attendeeID, _, _ string) ([]cls.Opening, error) {
	f.asked = attendeeID
	return []cls.Opening{{Session: cls.Session{ID: "s1", StartsAt: time.Date(2026, 12, 9, 17, 0, 0, 0, time.UTC)}, Title: "SYNTH Starfish", Free: 2}}, nil
}

func (f *fakeBooker) BookFor(_ context.Context, _ cls.Customer, sessionID, attendeeID string) (cls.Seat, error) {
	f.booked = sessionID + "/" + attendeeID
	return cls.Seat{Status: cls.SeatBooked}, f.bookErr
}

func (f *fakeBooker) CancelFor(context.Context, cls.Customer, string) (cls.Cancelled, error) {
	return cls.Cancelled{}, nil
}

func (f *fakeBooker) SeatsFor(context.Context, cls.Customer, []string, string, string) ([]cls.Seat, error) {
	return nil, nil
}

func pages(f *fakeBooker) *portalPages {
	return &portalPages{svc: f,
		dependents: func(context.Context, string, string) []string { return []string{synthChild} },
		name:       func(context.Context, string, string) string { return "SYNTH Ava" },
		today:      func() time.Time { return time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC) }}
}

// A guardian sees their child chosen and the classes that child may book;
// booking goes for the child and comes back with a notice.
func TestBookingPage(t *testing.T) {
	f := &fakeBooker{}
	p := pages(f)
	who := customerweb.Customer{TenantID: synthTenant, CustomerID: synthParent}
	rec := httptest.NewRecorder()
	p.page(rec, httptest.NewRequest(http.MethodGet, PortalPrefix+"book", nil), who)
	body := rec.Body.String()
	if f.asked != synthChild || !strings.Contains(body, "Classes SYNTH Ava can book") || !strings.Contains(body, "SYNTH Starfish") {
		t.Fatalf("page asked for %q: %s", f.asked, body)
	}
	form := url.Values{"attendee": {synthChild}, "session": {"s1"}}
	req := httptest.NewRequest(http.MethodPost, PortalPrefix+"book", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	p.book(rec, req, who)
	if f.booked != "s1/"+synthChild || !strings.Contains(rec.Header().Get("Location"), "notice=booked") {
		t.Fatalf("book = %q, %q", f.booked, rec.Header().Get("Location"))
	}
	f.bookErr = cls.ErrNotEligible
	req = httptest.NewRequest(http.MethodPost, PortalPrefix+"book", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	p.book(rec, req, who)
	if !strings.Contains(rec.Header().Get("Location"), "error=eligible") {
		t.Fatalf("not eligible went to %q", rec.Header().Get("Location"))
	}
	// Someone the customer does not act for is not offered.
	rec = httptest.NewRecorder()
	p.page(rec, httptest.NewRequest(http.MethodGet, PortalPrefix+"book?for=9f1f7a3e-1c2b-4d5e-8f90-0a1b2c3d4e5f", nil), who)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("a stranger's page = %d", rec.Code)
	}
}
