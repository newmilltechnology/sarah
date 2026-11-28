package estimates

import (
	"testing"
	"time"

	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/server"
)

func TestBookingsOf(t *testing.T) {
	hst := time.FixedZone("HST", -10*3600)
	// Synthetic ids only.
	appts := []scheduling.Appointment{
		{ID: "a1", CustomerRef: "c1", TypeID: "t1", Status: scheduling.Booked,
			CreatedAt: time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC), Start: time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)},
		{ID: "a2", CustomerRef: "c1", Status: scheduling.Confirmed, Start: time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)},
		{ID: "a3", CustomerRef: "c1", Status: scheduling.Cancelled},
	}
	got := bookingsOf(appts, hst)
	if len(got) != 2 {
		t.Fatalf("got %d bookings", len(got))
	}
	// Dates are the clinic's, not UTC's.
	if got[0].BookedOn != (estapi.Date{Year: 2026, Month: time.November, Day: 20}) ||
		got[0].ServiceOn != (estapi.Date{Year: 2026, Month: time.December, Day: 1}) {
		t.Fatalf("dates %+v", got[0])
	}
}

func TestClientAddress(t *testing.T) {
	if got := clientAddress("1 SYNTH Lane", "", "Synthtown", "HI", "96813"); got != "1 SYNTH Lane, Synthtown, HI 96813" {
		t.Fatalf("got %q", got)
	}
	if got := clientAddress("", "", "", "", ""); got != "" {
		t.Fatalf("got %q", got)
	}
}

// Without the client record in the build, Data refuses cleanly.
func TestModuleShape(t *testing.T) {
	m := Module()
	if m.Name != "estimates" || len(m.Requires) != 2 || m.Migrations == nil || m.Settings == nil || m.Data == nil {
		t.Fatalf("estimates module %+v", m)
	}
	if err := m.Data(&module.Context{Deps: &server.Deps{}}); err == nil {
		t.Fatal("Data built without the client record")
	}
}
