//go:build !assembly || m_stafftime

package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The staff time calls (/v1/stafftime/...). The server mounts them when it
// carries the staff time module; when it does not, they answer 404. Hours
// are counted by the server; the window only shows them.

// Punch is one clock-in, with its clock-out once made.
type Punch struct {
	ID        string     `json:"id"`
	UserID    string     `json:"user_id"`
	In        time.Time  `json:"clock_in"`
	Out       *time.Time `json:"clock_out"`
	Source    string     `json:"source"`
	Note      string     `json:"note,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	Edited    bool       `json:"edited"`
}

// PayPeriod is one pay period, as "YYYY-MM-DD" dates, end inclusive.
type PayPeriod struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// TimeDay is one day of a timesheet.
type TimeDay struct {
	Date      string  `json:"date"`
	Punches   []Punch `json:"punches"`
	Worked    int     `json:"worked_minutes"`
	Scheduled *int    `json:"scheduled_minutes"`
}

// TimeWeek is one workweek's regular and overtime minutes.
type TimeWeek struct {
	Start    string `json:"week_start"`
	Regular  int    `json:"regular_minutes"`
	Overtime int    `json:"overtime_minutes"`
}

// Timesheet is one person's time for one pay period. Status is "open",
// "submitted" or "approved".
type Timesheet struct {
	UserID      string     `json:"user_id"`
	PeriodStart string     `json:"period_start"`
	PeriodEnd   string     `json:"period_end"`
	Status      string     `json:"status"`
	SubmittedAt *time.Time `json:"submitted_at"`
	ApprovedBy  string     `json:"approved_by,omitempty"`
	ApprovedAt  *time.Time `json:"approved_at"`
	Days        []TimeDay  `json:"days"`
	Weeks       []TimeWeek `json:"weeks"`
	Regular     int        `json:"regular_minutes"`
	Overtime    int        `json:"overtime_minutes"`
	Flags       []string   `json:"flags"`
}

// TimeSummaryRow is one person's line in an admin's period summary.
type TimeSummaryRow struct {
	UserID     string   `json:"user_id"`
	Name       string   `json:"name"`
	PayrollRef string   `json:"payroll_ref"`
	Status     string   `json:"status"`
	Regular    int      `json:"regular_minutes"`
	Overtime   int      `json:"overtime_minutes"`
	Flags      []string `json:"flags"`
	HasTime    bool     `json:"has_time"`
}

// PayrollFile is a payroll export: the CSV bytes and what the server says
// about them.
type PayrollFile struct {
	ID       string
	SHA256   string
	Filename string
	Data     []byte
}

// NotReadyError is the server's answer when an export is asked for while
// some people's timesheets are not approved.
type NotReadyError struct {
	*APIError
	UserIDs []string
}

// Unwrap lets errors.As find the APIError.
func (e *NotReadyError) Unwrap() error { return e.APIError }

// payrollName is the only file name the window keeps from the server.
var payrollName = regexp.MustCompile(`^payroll-\d{4}-\d{2}-\d{2}-to-\d{4}-\d{2}-\d{2}\.csv$`)

// ClockIn starts a punch for the caller.
func (c *Client) ClockIn(ctx context.Context, note string) (Punch, error) {
	var out struct {
		Punch Punch `json:"punch"`
	}
	return out.Punch, c.call(ctx, http.MethodPost, "/v1/stafftime/clock-in", map[string]string{"note": note}, nil, &out)
}

// ClockOut ends the caller's open punch.
func (c *Client) ClockOut(ctx context.Context, note string) (Punch, error) {
	var out struct {
		Punch Punch `json:"punch"`
	}
	return out.Punch, c.call(ctx, http.MethodPost, "/v1/stafftime/clock-out", map[string]string{"note": note}, nil, &out)
}

// CurrentPunch is the caller's open punch, or nil when clocked out.
func (c *Client) CurrentPunch(ctx context.Context) (*Punch, error) {
	var out struct {
		Punch *Punch `json:"punch"`
	}
	return out.Punch, c.call(ctx, http.MethodGet, "/v1/stafftime/current", nil, nil, &out)
}

// PayPeriods lists the pay periods around a date ("" for today).
func (c *Client) PayPeriods(ctx context.Context, around string) ([]PayPeriod, error) {
	route := "/v1/stafftime/periods"
	if around != "" {
		route += "?around=" + url.QueryEscape(around)
	}
	var out struct {
		Periods []PayPeriod `json:"periods"`
	}
	return out.Periods, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// Timesheet reads one person's timesheet; userID "" is the caller and
// periodStart "" is the current period.
func (c *Client) Timesheet(ctx context.Context, userID, periodStart string) (Timesheet, error) {
	q := url.Values{}
	if userID != "" {
		q.Set("user_id", userID)
	}
	if periodStart != "" {
		q.Set("period_start", periodStart)
	}
	route := "/v1/stafftime/timesheets"
	if len(q) > 0 {
		route += "?" + q.Encode()
	}
	var out struct {
		Timesheet Timesheet `json:"timesheet"`
	}
	return out.Timesheet, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

func (c *Client) sheetAction(ctx context.Context, action, userID, periodStart, reason string) (Timesheet, error) {
	in := map[string]string{"user_id": userID, "period_start": periodStart, "reason": reason}
	var out struct {
		Timesheet Timesheet `json:"timesheet"`
	}
	return out.Timesheet, c.call(ctx, http.MethodPost, "/v1/stafftime/timesheets/"+action, in, nil, &out)
}

// SubmitTimesheet submits a timesheet for approval; userID "" is the caller.
func (c *Client) SubmitTimesheet(ctx context.Context, userID, periodStart string) (Timesheet, error) {
	return c.sheetAction(ctx, "submit", userID, periodStart, "")
}

// ApproveTimesheet approves a submitted timesheet (admins).
func (c *Client) ApproveTimesheet(ctx context.Context, userID, periodStart string) (Timesheet, error) {
	return c.sheetAction(ctx, "approve", userID, periodStart, "")
}

// ReopenTimesheet opens a submitted or approved timesheet again (admins).
func (c *Client) ReopenTimesheet(ctx context.Context, userID, periodStart, reason string) (Timesheet, error) {
	return c.sheetAction(ctx, "reopen", userID, periodStart, reason)
}

// TimeSummary is every person's line for a period (admins).
func (c *Client) TimeSummary(ctx context.Context, periodStart string) ([]TimeSummaryRow, error) {
	route := "/v1/stafftime/summary"
	if periodStart != "" {
		route += "?period_start=" + url.QueryEscape(periodStart)
	}
	var out struct {
		Timesheets []TimeSummaryRow `json:"timesheets"`
	}
	return out.Timesheets, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

type punchIn struct {
	UserID   string    `json:"user_id,omitempty"`
	ClockIn  time.Time `json:"clock_in"`
	ClockOut time.Time `json:"clock_out"`
	Reason   string    `json:"reason"`
}

// AddPunch adds a whole punch for someone, with a reason (admins).
func (c *Client) AddPunch(ctx context.Context, userID string, in, out time.Time, reason string) (Punch, error) {
	var res struct {
		Punch Punch `json:"punch"`
	}
	return res.Punch, c.call(ctx, http.MethodPost, "/v1/stafftime/punches",
		punchIn{UserID: userID, ClockIn: in, ClockOut: out, Reason: reason}, nil, &res)
}

// EditPunch changes a punch's times, with a reason (admins).
func (c *Client) EditPunch(ctx context.Context, punchID string, in, out time.Time, reason string) (Punch, error) {
	var res struct {
		Punch Punch `json:"punch"`
	}
	return res.Punch, c.call(ctx, http.MethodPut, "/v1/stafftime/punches/"+url.PathEscape(punchID),
		punchIn{ClockIn: in, ClockOut: out, Reason: reason}, nil, &res)
}

// SetPayrollRef sets the reference the payroll file carries for a person
// (admins).
func (c *Client) SetPayrollRef(ctx context.Context, userID, ref string) error {
	return c.call(ctx, http.MethodPut, "/v1/stafftime/people/"+url.PathEscape(userID),
		map[string]string{"payroll_ref": ref}, nil, nil)
}

// ExportPayroll makes the payroll file for a period whose timesheets are
// all approved (admins). A period that is not ready is a *NotReadyError.
func (c *Client) ExportPayroll(ctx context.Context, periodStart string) (PayrollFile, error) {
	b, err := json.Marshal(map[string]string{"period_start": periodStart})
	if err != nil {
		return PayrollFile{}, errors.New("coreclient: encode request")
	}
	return c.payrollFile(ctx, http.MethodPost, "/v1/stafftime/exports", b)
}

func (c *Client) payrollFile(ctx context.Context, method, route string, body []byte) (PayrollFile, error) {
	if c.token == "" {
		return PayrollFile{}, ErrNotSignedIn
	}
	resp, err := c.do(ctx, method, route, body, true)
	if err != nil {
		return PayrollFile{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDataResponseBytes+1))
	if err != nil {
		return PayrollFile{}, errors.New("coreclient: read response")
	}
	if len(data) > maxDataResponseBytes {
		return PayrollFile{}, errors.New("coreclient: response body too large")
	}
	if !is2xx(resp.StatusCode) {
		var e struct {
			Error   string   `json:"error"`
			UserIDs []string `json:"user_ids"`
		}
		_ = json.Unmarshal(data, &e)
		api := &APIError{Status: resp.StatusCode, Code: e.Error}
		if e.Error == "not_ready" {
			return PayrollFile{}, &NotReadyError{APIError: api, UserIDs: e.UserIDs}
		}
		return PayrollFile{}, api
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") {
		return PayrollFile{}, errors.New("coreclient: export is not a CSV file")
	}
	name := "payroll.csv"
	if _, p, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && payrollName.MatchString(p["filename"]) {
		name = p["filename"]
	}
	return PayrollFile{ID: resp.Header.Get("X-Export-Id"), SHA256: resp.Header.Get("X-Export-Sha256"), Filename: name, Data: data}, nil
}
