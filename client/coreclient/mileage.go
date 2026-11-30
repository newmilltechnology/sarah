//go:build !assembly || m_mileage

package coreclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The mileage staff calls (/v1/mileage/...). The server mounts them when it
// carries the mileage module; when it does not, they answer 404. A trip's
// from and to can name a home: the window shows them and keeps them
// nowhere.

// MileageTrip is one drive for work. Distances are tenths of the unit.
type MileageTrip struct {
	ID        string     `json:"id"`
	UserID    string     `json:"user_id"`
	Date      string     `json:"date"`
	Tenths    int        `json:"tenths"`
	From      string     `json:"from"`
	To        string     `json:"to"`
	Purpose   string     `json:"purpose"`
	RefType   string     `json:"ref_type,omitempty"`
	RefID     string     `json:"ref_id,omitempty"`
	Status    string     `json:"status"`
	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
}

// MileageClaim is a trip's commute and claim, in tenths, and its amount in
// thousandths of the currency.
type MileageClaim struct {
	TripID  string `json:"trip_id"`
	Commute int    `json:"commute_tenths"`
	Claim   int    `json:"claim_tenths"`
	Amount  int    `json:"amount_thousandths"`
}

// MileagePeriod is a pay period.
type MileagePeriod struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// MileageView is the caller's trips in a pay period.
type MileageView struct {
	Period MileagePeriod  `json:"period"`
	Unit   string         `json:"unit"`
	Rate   int            `json:"rate_thousandths"`
	Trips  []MileageTrip  `json:"trips"`
	Claims []MileageClaim `json:"claims"`
}

// MileagePerson is one person's totals in a period.
type MileagePerson struct {
	UserID  string `json:"user_id"`
	Name    string `json:"name"`
	Trips   int    `json:"trips"`
	Driven  int    `json:"driven_tenths"`
	Commute int    `json:"commute_tenths"`
	Claim   int    `json:"claim_tenths"`
	Amount  int    `json:"amount_thousandths"`
	Paid    bool   `json:"paid"`
}

// TripInput is what adding or changing a trip sends.
type TripInput struct {
	Version int    `json:"version,omitempty"`
	Date    string `json:"date"`
	Tenths  int    `json:"tenths"`
	From    string `json:"from"`
	To      string `json:"to"`
	Purpose string `json:"purpose"`
	RefType string `json:"ref_type,omitempty"`
	RefID   string `json:"ref_id,omitempty"`
}

// MileagePurposes reads what a trip may be for.
func (c *Client) MileagePurposes(ctx context.Context) ([]string, error) {
	var out struct {
		Purposes []string `json:"purposes"`
	}
	return out.Purposes, c.call(ctx, http.MethodGet, "/v1/mileage/purposes", nil, nil, &out)
}

// MyMileage reads the caller's trips in the period starting periodStart,
// or the current one when it is "".
func (c *Client) MyMileage(ctx context.Context, periodStart string) (MileageView, error) {
	route := "/v1/mileage/mine"
	if periodStart != "" {
		route += "?period=" + url.QueryEscape(periodStart)
	}
	var out struct {
		View MileageView `json:"view"`
	}
	return out.View, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// AddTrip logs a trip.
func (c *Client) AddTrip(ctx context.Context, in TripInput) error {
	in.Version = 0
	return c.call(ctx, http.MethodPost, "/v1/mileage/trips", in, nil, nil)
}

// VoidTrip withdraws a trip; version is the version read.
func (c *Client) VoidTrip(ctx context.Context, id string, version int) error {
	return c.call(ctx, http.MethodPost, "/v1/mileage/trips/"+url.PathEscape(id)+"/void", map[string]int{"version": version}, nil, nil)
}

// MileageSummary reads each person's totals in a period.
func (c *Client) MileageSummary(ctx context.Context, periodStart string) (MileagePeriod, []MileagePerson, error) {
	route := "/v1/mileage/summary"
	if periodStart != "" {
		route += "?period=" + url.QueryEscape(periodStart)
	}
	var out struct {
		Period MileagePeriod   `json:"period"`
		People []MileagePerson `json:"people"`
	}
	return out.Period, out.People, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// MarkMileagePaid marks one person's submitted trips in a period paid.
func (c *Client) MarkMileagePaid(ctx context.Context, userID, periodStart string) (int, error) {
	var out struct {
		Paid int `json:"paid"`
	}
	return out.Paid, c.call(ctx, http.MethodPost, "/v1/mileage/paid", map[string]string{"user_id": userID, "period": periodStart}, nil, &out)
}

// ExportMileage downloads a period's trips as a CSV file.
func (c *Client) ExportMileage(ctx context.Context, periodStart string) ([]byte, error) {
	if c.token == "" {
		return nil, ErrNotSignedIn
	}
	resp, err := c.do(ctx, http.MethodGet, "/v1/mileage/export?period="+url.QueryEscape(periodStart), nil, true)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDataResponseBytes+1))
	if err != nil {
		return nil, errors.New("coreclient: read response")
	}
	if len(data) > maxDataResponseBytes {
		return nil, errors.New("coreclient: response body too large")
	}
	if !is2xx(resp.StatusCode) {
		return nil, newAPIError(resp, data)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") {
		return nil, errors.New("coreclient: export is not a CSV file")
	}
	return data, nil
}
