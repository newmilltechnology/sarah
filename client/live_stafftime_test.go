//go:build !assembly || m_stafftime

package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const fakePunch = "6c6c6c6c-0000-4000-8000-0000000000f1"

// stafftimeFake is the window's fake server with the staff time routes on.
type stafftimeFake struct {
	*fakeAPI
	off       bool
	open      bool
	status    string
	notReady  bool
	actionErr error
}

func (s *stafftimeFake) offErr() error { return &coreclient.APIError{Status: 404, Code: "not_found"} }

func (s *stafftimeFake) ClockIn(ctx context.Context, note string) (coreclient.Punch, error) {
	if s.actionErr != nil {
		return coreclient.Punch{}, s.actionErr
	}
	s.log("in:" + note)
	return coreclient.Punch{ID: fakePunch}, nil
}
func (s *stafftimeFake) ClockOut(ctx context.Context, note string) (coreclient.Punch, error) {
	s.log("out:" + note)
	return coreclient.Punch{ID: fakePunch}, nil
}
func (s *stafftimeFake) CurrentPunch(ctx context.Context) (*coreclient.Punch, error) {
	if s.off {
		return nil, s.offErr()
	}
	if !s.open {
		return nil, nil
	}
	return &coreclient.Punch{ID: fakePunch, In: time.Date(2026, 11, 23, 8, 0, 0, 0, time.UTC), Note: "SYNTH <early>"}, nil
}
func (s *stafftimeFake) PayPeriods(ctx context.Context, around string) ([]coreclient.PayPeriod, error) {
	if s.off {
		return nil, s.offErr()
	}
	s.log("periods:" + around)
	return []coreclient.PayPeriod{{Start: "2026-11-01", End: "2026-11-14"}, {Start: "2026-11-15", End: "2026-11-28"}}, nil
}
func (s *stafftimeFake) sheet(user, period string) coreclient.Timesheet {
	in := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	out := in.Add(8*time.Hour + 30*time.Minute)
	sched := 480
	return coreclient.Timesheet{UserID: user, PeriodStart: period, PeriodEnd: "2026-11-28", Status: s.status,
		Days: []coreclient.TimeDay{{Date: "2026-11-16", Worked: 510, Scheduled: &sched,
			Punches: []coreclient.Punch{{ID: fakePunch, In: in, Out: &out, Source: "admin", Edited: true, Note: "SYNTH <script>x</script>"}}}},
		Weeks:   []coreclient.TimeWeek{{Start: "2026-11-15", Regular: 510}},
		Regular: 510, Flags: []string{"edited", "unknown_flag"}}
}
func (s *stafftimeFake) Timesheet(ctx context.Context, user, period string) (coreclient.Timesheet, error) {
	s.log("sheet:" + user + ":" + period)
	return s.sheet(user, period), nil
}
func (s *stafftimeFake) SubmitTimesheet(ctx context.Context, user, period string) (coreclient.Timesheet, error) {
	s.log("submit:" + user + ":" + period)
	return s.sheet(user, period), nil
}
func (s *stafftimeFake) ApproveTimesheet(ctx context.Context, user, period string) (coreclient.Timesheet, error) {
	s.log("approve:" + user + ":" + period)
	return s.sheet(user, period), nil
}
func (s *stafftimeFake) ReopenTimesheet(ctx context.Context, user, period, reason string) (coreclient.Timesheet, error) {
	s.log("reopen:" + user + ":" + period + ":" + reason)
	return s.sheet(user, period), nil
}
func (s *stafftimeFake) TimeSummary(ctx context.Context, period string) ([]coreclient.TimeSummaryRow, error) {
	if s.off {
		return nil, s.offErr()
	}
	return []coreclient.TimeSummaryRow{
		{UserID: fakeAdmin, Name: "SYNTH Admin", PayrollRef: "SYNTH-1", Status: "approved", Regular: 2400, Overtime: 75, HasTime: true},
		{UserID: fakeClinician, Name: "SYNTH <Clinician>", Status: s.status, Regular: 510, HasTime: true, Flags: []string{"open_punch"}},
	}, nil
}
func (s *stafftimeFake) AddPunch(ctx context.Context, user string, in, out time.Time, reason string) (coreclient.Punch, error) {
	s.log("add:" + user + ":" + in.Format(time.RFC3339) + ":" + out.Format(time.RFC3339) + ":" + reason)
	return coreclient.Punch{ID: fakePunch}, nil
}
func (s *stafftimeFake) EditPunch(ctx context.Context, id string, in, out time.Time, reason string) (coreclient.Punch, error) {
	if s.actionErr != nil {
		return coreclient.Punch{}, s.actionErr
	}
	s.log("edit:" + id + ":" + in.Format(time.RFC3339) + ":" + out.Format(time.RFC3339) + ":" + reason)
	return coreclient.Punch{ID: id}, nil
}
func (s *stafftimeFake) SetPayrollRef(ctx context.Context, user, ref string) error {
	s.log("ref:" + user + ":" + ref)
	return nil
}
func (s *stafftimeFake) ExportPayroll(ctx context.Context, period string) (coreclient.PayrollFile, error) {
	if s.notReady {
		return coreclient.PayrollFile{}, &coreclient.NotReadyError{APIError: &coreclient.APIError{Status: 409, Code: "not_ready"}, UserIDs: []string{fakeClinician}}
	}
	s.log("export:" + period)
	return coreclient.PayrollFile{ID: "x1", Filename: "payroll-" + period + "-to-2026-11-28.csv", Data: []byte("payroll_ref,staff_name\r\nSYNTH-1,SYNTH Admin\r\n")}, nil
}

func (s *stafftimeFake) called(c string) bool {
	for _, x := range s.calls {
		if x == c {
			return true
		}
	}
	return false
}

func signedInTime(t *testing.T, role string) (*liveHandler, *stafftimeFake) {
	t.Helper()
	s := &stafftimeFake{fakeAPI: &fakeAPI{role: role}, status: "open"}
	h := newLiveHandler(s, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, s
}

func TestTimeOff(t *testing.T) {
	h, s := signedInTime(t, "admin")
	s.off = true
	body := send(h, http.MethodGet, "/time", nil).Body.String()
	if !strings.Contains(body, "Staff time is off") || strings.Contains(body, "Clock in</button>") {
		t.Fatal("off page not shown")
	}
	if !strings.Contains(body, `href="/time">Time</a>`) {
		t.Fatal("no nav link")
	}
	if body := send(h, http.MethodGet, "/time/team", nil).Body.String(); !strings.Contains(body, "Staff time is off") {
		t.Fatal("team page not off")
	}
	hp, _ := signedIn(t, "admin")
	if body := send(hp, http.MethodGet, "/time", nil).Body.String(); !strings.Contains(body, "Staff time is off") {
		t.Fatal("no-stafftime API not shown as off")
	}
}

func TestTimeNavRoles(t *testing.T) {
	has := func(role string) bool {
		for _, k := range navKeys(coreclient.Me{Role: role}) {
			if k == "time" {
				return true
			}
		}
		return false
	}
	for _, r := range []string{"admin", "clinician", "front_desk", "maintenance_tech"} {
		if !has(r) {
			t.Fatalf("%s has no Time link", r)
		}
	}
	if has("vendor") {
		t.Fatal("vendor has a Time link")
	}
}

func TestTimeClockAndSheet(t *testing.T) {
	h, s := signedInTime(t, "clinician")
	rec := send(h, http.MethodGet, "/time", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Clock in</button>") || !strings.Contains(body, `value="2026-11-15" selected`) ||
		!s.called("sheet::2026-11-15") || !strings.Contains(body, "8:30") || !strings.Contains(body, "Changed by an admin") ||
		strings.Contains(body, "unknown_flag") || strings.Contains(body, "<script>x") || !strings.Contains(body, "Submit for approval") ||
		strings.Contains(body, "Team timesheets") || strings.Contains(body, "Save change") {
		t.Fatalf("time page = %d %s", rec.Code, body)
	}
	rec = send(h, http.MethodPost, "/time/clock-in", url.Values{"note": {" SYNTH start "}})
	if rec.Header().Get("Location") != "/time?notice=in" || !s.called("in:SYNTH start") {
		t.Fatalf("clock-in = %q %v", rec.Header().Get("Location"), s.calls)
	}
	s.open = true
	if body := send(h, http.MethodGet, "/time?notice=in", nil).Body.String(); !strings.Contains(body, "Clock out</button>") ||
		!strings.Contains(body, "Clocked in.") || !strings.Contains(body, "SYNTH &lt;early&gt;") {
		t.Fatal("open punch not shown")
	}
	send(h, http.MethodPost, "/time/clock-out", url.Values{})
	if !s.called("out:") {
		t.Fatal("clock-out not sent")
	}
	// A refused clock-in says why, in the module's words.
	s.actionErr = &coreclient.APIError{Status: 409, Code: "conflict"}
	if body := send(h, http.MethodPost, "/time/clock-in", url.Values{}).Body.String(); !strings.Contains(body, "punch still open") {
		t.Fatal("conflict not explained")
	}
	if body := send(h, http.MethodPost, "/time/clock-in", url.Values{"note": {strings.Repeat("x", 281)}}).Body.String(); !strings.Contains(body, "up to 280") {
		t.Fatal("long note sent")
	}
	rec = send(h, http.MethodPost, "/time/submit", url.Values{"period": {"2026-11-01"}})
	if rec.Header().Get("Location") != "/time?notice=submitted&period=2026-11-01" || !s.called("submit::2026-11-01") {
		t.Fatalf("submit = %q", rec.Header().Get("Location"))
	}
	// A bad period from the address is the current one.
	send(h, http.MethodGet, "/time?period=../x", nil)
	if !s.called("periods:") {
		t.Fatal("bad period passed on")
	}
	if rec := send(h, http.MethodGet, "/time/nope", nil); rec.Code != 404 {
		t.Fatalf("unknown = %d", rec.Code)
	}
}

func TestTimeTeamAndExport(t *testing.T) {
	h, s := signedInTime(t, "admin")
	rec := send(h, http.MethodGet, "/time/team?period=2026-11-15", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "SYNTH &lt;Clinician&gt;") || !strings.Contains(body, "40:00") || !strings.Contains(body, "1:15") ||
		!strings.Contains(body, "A punch is still open") || !strings.Contains(body, "disabled") {
		t.Fatalf("team = %d %s", rec.Code, body)
	}
	s.notReady = true
	body = send(h, http.MethodPost, "/time/export", url.Values{"period": {"2026-11-15"}}).Body.String()
	if !strings.Contains(body, "not approved yet") || !strings.Contains(body, "<li>SYNTH &lt;Clinician&gt;</li>") {
		t.Fatalf("not-ready = %s", body)
	}
	s.notReady, s.status = false, "approved"
	if body := send(h, http.MethodGet, "/time/team?period=2026-11-15", nil).Body.String(); strings.Contains(body, "disabled") {
		t.Fatal("ready period still disabled")
	}
	rec = send(h, http.MethodPost, "/time/export", url.Values{"period": {"2026-11-15"}})
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="payroll-2026-11-15-to-2026-11-28.csv"` ||
		rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Body.String(), "payroll_ref,") || !s.called("export:2026-11-15") {
		t.Fatalf("export = %d %v", rec.Code, rec.Header())
	}
	if body := send(h, http.MethodPost, "/time/export", url.Values{}).Body.String(); !strings.Contains(body, "Pick a pay period") {
		t.Fatal("export without a period")
	}
}

func TestTimePersonEdits(t *testing.T) {
	h, s := signedInTime(t, "admin")
	base := "/time/team/" + fakeClinician
	rec := send(h, http.MethodGet, base+"?period=2026-11-15", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "<h1>SYNTH &lt;Clinician&gt;</h1>") || !strings.Contains(body, "Save change") ||
		!strings.Contains(body, `value="2026-11-16T09:00"`) || !strings.Contains(body, "Add a punch") || strings.Contains(body, ">Approve</button>") ||
		!s.called("sheet:"+fakeClinician+":2026-11-15") {
		t.Fatalf("person = %d %s", rec.Code, body)
	}
	rec = send(h, http.MethodPost, base+"/punches/"+fakePunch, url.Values{"period": {"2026-11-15"},
		"clock_in": {"2026-11-16T09:15"}, "clock_out": {"2026-11-16T17:00"}, "reason": {"SYNTH forgot"}})
	if rec.Header().Get("Location") != base+"?notice=edited&period=2026-11-15" ||
		!s.called("edit:"+fakePunch+":2026-11-16T09:15:00Z:2026-11-16T17:00:00Z:SYNTH forgot") {
		t.Fatalf("edit = %q %v", rec.Header().Get("Location"), s.calls)
	}
	// Out before in, or no reason, stays on the page.
	n := len(s.calls)
	body = send(h, http.MethodPost, base+"/punches", url.Values{"clock_in": {"2026-11-16T17:00"}, "clock_out": {"2026-11-16T09:00"}, "reason": {"SYNTH"}}).Body.String()
	if !strings.Contains(body, "a later clock-out") || s.called("add:") || len(s.calls) < n {
		t.Fatal("bad punch sent")
	}
	send(h, http.MethodPost, base+"/punches", url.Values{"clock_in": {"2026-11-17T09:00"}, "clock_out": {"2026-11-17T12:00"}, "reason": {"SYNTH added"}})
	if !s.called("add:" + fakeClinician + ":2026-11-17T09:00:00Z:2026-11-17T12:00:00Z:SYNTH added") {
		t.Fatalf("add not sent: %v", s.calls)
	}
	s.actionErr = &coreclient.APIError{Status: 409, Code: "locked"}
	if body := send(h, http.MethodPost, base+"/punches/"+fakePunch, url.Values{"clock_in": {"2026-11-16T09:15"}, "clock_out": {"2026-11-16T17:00"}, "reason": {"SYNTH"}}).Body.String(); !strings.Contains(body, "Reopen it to change it") {
		t.Fatal("locked not explained")
	}
	s.actionErr = nil
	if body := send(h, http.MethodPost, base+"/ref", url.Values{"payroll_ref": {"bad ref!"}}).Body.String(); !strings.Contains(body, "1 to 64 letters") || s.called("ref:") {
		t.Fatal("bad ref sent")
	}
	send(h, http.MethodPost, base+"/ref", url.Values{"payroll_ref": {"SYNTH-2"}})
	if !s.called("ref:" + fakeClinician + ":SYNTH-2") {
		t.Fatal("ref not sent")
	}
	s.status = "submitted"
	body = send(h, http.MethodGet, base, nil).Body.String()
	if !strings.Contains(body, ">Approve</button>") || strings.Contains(body, "Save change") || strings.Contains(body, "Add a punch") {
		t.Fatal("submitted sheet still editable or not approvable")
	}
	send(h, http.MethodPost, base+"/approve", url.Values{"period": {"2026-11-15"}})
	if !s.called("approve:" + fakeClinician + ":2026-11-15") {
		t.Fatal("approve not sent")
	}
	if body := send(h, http.MethodPost, base+"/reopen", url.Values{"reason": {" "}}).Body.String(); !strings.Contains(body, "Say why") {
		t.Fatal("reopen without a reason")
	}
	send(h, http.MethodPost, base+"/reopen", url.Values{"period": {"2026-11-15"}, "reason": {"SYNTH fix"}})
	if !s.called("reopen:" + fakeClinician + ":2026-11-15:SYNTH fix") {
		t.Fatal("reopen not sent")
	}
	if rec := send(h, http.MethodPost, base+"/nope", url.Values{}); rec.Code != 404 {
		t.Fatalf("unknown action = %d", rec.Code)
	}
	if rec := send(h, http.MethodGet, "/time/team/", nil); rec.Code != 404 {
		t.Fatalf("empty user = %d", rec.Code)
	}
}
