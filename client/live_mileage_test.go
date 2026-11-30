//go:build !assembly || m_mileage

package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const fakeTrip = "6d6d6d6d-0000-4000-8000-0000000000a1"

// mileageFake is the window's fake server with the mileage routes on.
type mileageFake struct {
	*fakeAPI
	off       bool
	paid      bool
	actionErr error
}

func (m *mileageFake) offErr() error { return &coreclient.APIError{Status: 404, Code: "not_found"} }

func (m *mileageFake) MileagePurposes(ctx context.Context) ([]string, error) {
	return []string{"Supplier run", "Between work sites"}, nil
}
func (m *mileageFake) MyMileage(ctx context.Context, period string) (coreclient.MileageView, error) {
	if m.off {
		return coreclient.MileageView{}, m.offErr()
	}
	if period != "" && period != "2026-11-18" && period != "2026-11-04" {
		return coreclient.MileageView{}, &coreclient.APIError{Status: 400, Code: "invalid"}
	}
	m.log("mine:" + period)
	return coreclient.MileageView{Period: coreclient.MileagePeriod{Start: "2026-11-18", End: "2026-12-01"}, Unit: "km", Rate: 605,
		Trips: []coreclient.MileageTrip{
			{ID: fakeTrip, Date: "2026-11-23", Tenths: 625, From: "SYNTH <home>", To: "SYNTH site", Purpose: "Supplier run", Status: "submitted", Version: 2},
			{ID: "6d6d6d6d-0000-4000-8000-0000000000a2", Date: "2026-11-22", Tenths: 100, Purpose: "Supplier run", Status: "voided", Version: 3},
		},
		Claims: []coreclient.MileageClaim{{TripID: fakeTrip, Commute: 400, Claim: 225, Amount: 13610}}}, nil
}
func (m *mileageFake) AddTrip(ctx context.Context, in coreclient.TripInput) error {
	if m.actionErr != nil {
		return m.actionErr
	}
	m.log("add:" + in.Date + ":" + strconv.Itoa(in.Tenths) + ":" + in.From + ":" + in.To + ":" + in.Purpose)
	return nil
}
func (m *mileageFake) VoidTrip(ctx context.Context, id string, version int) error {
	m.log("void:" + id + ":" + strconv.Itoa(version))
	return nil
}
func (m *mileageFake) MileageSummary(ctx context.Context, period string) (coreclient.MileagePeriod, []coreclient.MileagePerson, error) {
	if m.off {
		return coreclient.MileagePeriod{}, nil, m.offErr()
	}
	if m.role != "admin" {
		return coreclient.MileagePeriod{}, nil, &coreclient.APIError{Status: 403, Code: "forbidden"}
	}
	return coreclient.MileagePeriod{Start: "2026-11-18", End: "2026-12-01"}, []coreclient.MileagePerson{
		{UserID: fakeAdmin, Name: "SYNTH Admin", Trips: 1, Driven: 500, Commute: 400, Claim: 100, Amount: 6050, Paid: m.paid},
		{UserID: fakeClinician, Name: "SYNTH <Crew>", Trips: 2, Driven: 900, Claim: 900, Amount: 54450},
	}, nil
}
func (m *mileageFake) MarkMileagePaid(ctx context.Context, user, period string) (int, error) {
	m.log("paid:" + user + ":" + period)
	return 1, nil
}
func (m *mileageFake) ExportMileage(ctx context.Context, period string) ([]byte, error) {
	m.log("export:" + period)
	return []byte("date,staff_name\r\n2026-11-23,SYNTH Admin\r\n"), nil
}

func (m *mileageFake) called(c string) bool {
	for _, x := range m.calls {
		if x == c {
			return true
		}
	}
	return false
}

func signedInMileage(t *testing.T, role string) (*liveHandler, *mileageFake) {
	t.Helper()
	m := &mileageFake{fakeAPI: &fakeAPI{role: role}}
	h := newLiveHandler(m, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, m
}

func TestMileageOffAndRoles(t *testing.T) {
	h, m := signedInMileage(t, "admin")
	m.off = true
	if body := send(h, http.MethodGet, "/mileage", nil).Body.String(); !strings.Contains(body, "Mileage is off") || !strings.Contains(body, `href="/mileage">Mileage</a>`) {
		t.Fatal("off page not shown")
	}
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/mileage", nil).Body.String(); !strings.Contains(body, "Mileage is off") {
		t.Fatal("no-mileage API not shown as off")
	}
	for role, want := range map[string]bool{"admin": true, "maintenance_tech": true, "front_desk": true, "vendor": false} {
		if mileageRole(coreclient.Me{Role: role}) != want {
			t.Errorf("%s link %v", role, !want)
		}
	}
}

func TestMileageMyTrips(t *testing.T) {
	h, m := signedInMileage(t, "maintenance_tech")
	rec := send(h, http.MethodGet, "/mileage", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !m.called("mine:") || !strings.Contains(body, "62.5") || !strings.Contains(body, "22.5") ||
		!strings.Contains(body, "13.61") || !strings.Contains(body, "0.605 a km") || !strings.Contains(body, "SYNTH &lt;home&gt;") ||
		!strings.Contains(body, `?period=2026-11-04">Earlier`) || !strings.Contains(body, `?period=2026-12-02">Later`) ||
		strings.Contains(body, "Team mileage") || strings.Count(body, "Withdraw</button>") != 1 {
		t.Fatalf("page = %d %s", rec.Code, body)
	}
	rec = send(h, http.MethodPost, "/mileage/trips", url.Values{"period": {"2026-11-18"}, "date": {"2026-11-23"}, "distance": {" 12.5 "},
		"from": {"SYNTH yard"}, "to": {"SYNTH site"}, "purpose": {"Supplier run"}})
	if rec.Header().Get("Location") != "/mileage?notice=added&period=2026-11-18" || !m.called("add:2026-11-23:125:SYNTH yard:SYNTH site:Supplier run") {
		t.Fatalf("add = %q %v", rec.Header().Get("Location"), m.calls)
	}
	for _, d := range []string{"12.55", "0", "abc", "-3", "20001"} {
		body := send(h, http.MethodPost, "/mileage/trips", url.Values{"date": {"2026-11-23"}, "distance": {d}, "purpose": {"Supplier run"}}).Body.String()
		if !strings.Contains(body, "one decimal") || !strings.Contains(body, `value="`+d+`"`) {
			t.Errorf("distance %q not refused", d)
		}
	}
	m.actionErr = &coreclient.APIError{Status: 400, Code: "invalid"}
	if body := send(h, http.MethodPost, "/mileage/trips", url.Values{"date": {"2026-11-23"}, "distance": {"5"}, "purpose": {"x"}}).Body.String(); rec.Code == 0 || !strings.Contains(body, "Add a trip") {
		t.Fatal("refusal not shown on the page")
	}
	rec = send(h, http.MethodPost, "/mileage/trips/"+fakeTrip+"/void", url.Values{"version": {"2"}, "period": {"2026-11-18"}})
	if rec.Header().Get("Location") != "/mileage?notice=voided&period=2026-11-18" || !m.called("void:"+fakeTrip+":2") {
		t.Fatalf("void = %q", rec.Header().Get("Location"))
	}
	if rec := send(h, http.MethodPost, "/mileage/trips/x/void", url.Values{"version": {"2"}}); rec.Code != 400 {
		t.Fatalf("bad id = %d", rec.Code)
	}
	if body := send(h, http.MethodGet, "/mileage?period=2026-11-19", nil).Body.String(); !strings.Contains(body, "not the start of a pay period") {
		t.Fatal("bad period not explained")
	}
	if body := send(h, http.MethodGet, "/mileage/team", nil).Body.String(); !strings.Contains(body, "Your role may not") {
		t.Fatal("team page open to crew")
	}
}

func TestMileageTeamPayAndFile(t *testing.T) {
	h, m := signedInMileage(t, "admin")
	body := send(h, http.MethodGet, "/mileage/team?period=2026-11-18", nil).Body.String()
	if !strings.Contains(body, "SYNTH &lt;Crew&gt;") || strings.Count(body, "Mark paid</button>") != 2 || !strings.Contains(body, "<b>60.50</b>") {
		t.Fatalf("team = %s", body)
	}
	rec := send(h, http.MethodPost, "/mileage/team/paid", url.Values{"user": {fakeClinician}, "period": {"2026-11-18"}})
	if rec.Header().Get("Location") != "/mileage/team?notice=paid&period=2026-11-18" || !m.called("paid:"+fakeClinician+":2026-11-18") {
		t.Fatalf("paid = %q", rec.Header().Get("Location"))
	}
	m.paid = true
	if body := send(h, http.MethodGet, "/mileage/team?period=2026-11-18&notice=paid", nil).Body.String(); strings.Count(body, "Mark paid</button>") != 1 || !strings.Contains(body, "Marked paid.") {
		t.Fatal("paid not shown")
	}
	rec = send(h, http.MethodPost, "/mileage/export", url.Values{"period": {"2026-11-18"}})
	if rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" || !strings.Contains(rec.Header().Get("Content-Disposition"), "mileage-2026-11-18.csv") ||
		!strings.HasPrefix(rec.Body.String(), "date,staff_name") {
		t.Fatalf("export = %v", rec.Header())
	}
}

func TestPeriodNeighbours(t *testing.T) {
	for _, c := range [][4]string{
		{"2026-11-18", "2026-12-01", "2026-11-04", "2026-12-02"},
		{"2026-11-23", "2026-11-29", "2026-11-16", "2026-11-30"},
		{"2026-03-01", "2026-03-15", "2026-02-16", "2026-03-16"},
		{"2026-02-16", "2026-02-28", "2026-02-01", "2026-03-01"},
		{"2026-01-01", "2026-01-15", "2025-12-16", "2026-01-16"},
	} {
		if p, n := periodNeighbours(c[0], c[1]); p != c[2] || n != c[3] {
			t.Errorf("%s..%s = %s %s", c[0], c[1], p, n)
		}
	}
}

func TestMileageOffice(t *testing.T) {
	if !mileageOffice(coreclient.Me{Role: "front_desk", Build: "construction"}) || mileageOffice(coreclient.Me{Role: "front_desk", Build: "clinic"}) ||
		!mileageOffice(coreclient.Me{Role: "admin"}) || mileageOffice(coreclient.Me{Role: "maintenance_tech", Build: "construction"}) {
		t.Fatal("office roles")
	}
}
