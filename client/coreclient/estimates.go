//go:build !assembly || m_estimates

package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// The Good Faith Estimate and superbill calls (the Estimates module). Money
// is integer cents; dates are "YYYY-MM-DD".

// ReasonError is an APIError that names the rule a form broke, by a fixed
// key (never a value), so the window can say what to fix.
type ReasonError struct {
	*APIError
	Reason string
}

func (e *ReasonError) Unwrap() error { return e.APIError }

// Fee is one fee schedule entry.
type Fee struct {
	ID                string `json:"id,omitempty"`
	AppointmentTypeID string `json:"appointment_type_id"`
	Code              string `json:"code"`
	Label             string `json:"label"`
	PriceCents        int64  `json:"price_cents"`
	DefaultUnits      int    `json:"default_units"`
	Active            bool   `json:"active"`
}

// BillingIdentity is the clinic's billing details. TIN comes back masked;
// sending the masked value (or "") keeps the one on file.
type BillingIdentity struct {
	LegalName    string `json:"legal_name"`
	NPI          string `json:"npi"`
	TIN          string `json:"tin"`
	AddressLine1 string `json:"address_line1"`
	AddressLine2 string `json:"address_line2"`
	City         string `json:"city"`
	State        string `json:"state"`
	Postal       string `json:"postal"`
	Phone        string `json:"phone"`
	DefaultPOS   string `json:"default_pos"`
}

// ClinicianBilling is one clinician's billing details.
type ClinicianBilling struct {
	UserID       string `json:"user_id"`
	NPI          string `json:"npi"`
	LicenceType  string `json:"licence_type"`
	LicenceState string `json:"licence_state"`
	Taxonomy     string `json:"taxonomy"`
}

// EstimateLine is one service line of an estimate or superbill.
type EstimateLine struct {
	RenderingClinicianID string   `json:"rendering_clinician_id,omitempty"`
	AppointmentID        string   `json:"appointment_id,omitempty"`
	DateOfService        string   `json:"date_of_service"`
	Code                 string   `json:"code"`
	Modifiers            []string `json:"modifiers"`
	Label                string   `json:"label"`
	Units                int      `json:"units"`
	ChargeCents          int64    `json:"charge_cents"`
	PlaceOfService       string   `json:"place_of_service"`
	DiagPointers         []int    `json:"diag_pointers"`
	RenderingNPI         string   `json:"rendering_npi,omitempty"`
	PaidCents            int64    `json:"paid_cents,omitempty"`
}

// Recurring is the scope of an estimate for recurring care.
type Recurring struct {
	Every string `json:"every"`
	Count int    `json:"count"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// NewEstimate is what issuing an estimate sends.
type NewEstimate struct {
	PrimaryService string         `json:"primary_service"`
	ScheduledOn    string         `json:"scheduled_on"`
	Recurring      *Recurring     `json:"recurring"`
	Diagnoses      []string       `json:"diagnoses"`
	Lines          []EstimateLine `json:"lines"`
	DueBy          string         `json:"due_by"`
	Delivery       string         `json:"delivery"`
	SupersedesID   string         `json:"supersedes_id"`
}

// Estimate is an issued Good Faith Estimate.
type Estimate struct {
	ID             string         `json:"id"`
	ClientID       string         `json:"client_id"`
	ClientName     string         `json:"client_name"`
	ClientDOB      string         `json:"client_dob"`
	PrimaryService string         `json:"primary_service"`
	ScheduledOn    string         `json:"scheduled_on"`
	Recurring      *Recurring     `json:"recurring"`
	Diagnoses      []string       `json:"diagnoses"`
	Lines          []EstimateLine `json:"lines"`
	TotalCents     int64          `json:"total_cents"`
	Status         string         `json:"status"`
	DueBy          string         `json:"due_by"`
	IssuedAt       *time.Time     `json:"issued_at"`
	Delivery       string         `json:"delivery"`
	SupersedesID   string         `json:"supersedes_id"`
}

// NewSuperbill is what issuing a superbill sends.
type NewSuperbill struct {
	PeriodFrom string         `json:"period_from"`
	PeriodTo   string         `json:"period_to"`
	Diagnoses  []string       `json:"diagnoses"`
	Lines      []EstimateLine `json:"lines"`
}

// Superbill is an issued superbill.
type Superbill struct {
	ID             string         `json:"id"`
	ClientID       string         `json:"client_id"`
	ClientName     string         `json:"client_name"`
	PeriodFrom     string         `json:"period_from"`
	PeriodTo       string         `json:"period_to"`
	Diagnoses      []string       `json:"diagnoses"`
	Lines          []EstimateLine `json:"lines"`
	TotalCents     int64          `json:"total_cents"`
	TotalPaidCents int64          `json:"total_paid_cents"`
	IssuedAt       *time.Time     `json:"issued_at"`
}

// EstimateDue is a self-pay booking that still needs an estimate.
type EstimateDue struct {
	AppointmentID string `json:"appointment_id"`
	ClientID      string `json:"client_id"`
	TypeID        string `json:"type_id"`
	BookedOn      string `json:"booked_on"`
	ServiceOn     string `json:"service_on"`
	DueBy         string `json:"due_by"`
	Rule          string `json:"rule"`
	Overdue       bool   `json:"overdue"`
}

// estCall is call, keeping the reason key of a refused form.
func (c *Client) estCall(ctx context.Context, method, route string, in, out any) error {
	if c.token == "" {
		return ErrNotSignedIn
	}
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("coreclient: encode request")
		}
		body = b
	}
	if len(body) > maxDataRequestBytes {
		return errors.New("coreclient: request body too large")
	}
	resp, err := c.do(ctx, method, route, body, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDataResponseBytes+1))
	if err != nil {
		return errors.New("coreclient: read response")
	}
	if len(data) > maxDataResponseBytes {
		return errors.New("coreclient: response body too large")
	}
	if !is2xx(resp.StatusCode) {
		return reasonError(resp, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("coreclient: %s: invalid response", route)
	}
	return nil
}

// Fees lists the fee schedule.
func (c *Client) Fees(ctx context.Context) ([]Fee, error) {
	var out []Fee
	return out, c.estCall(ctx, http.MethodGet, "/v1/estimates/fees", nil, &out)
}

// PutFee adds a fee (no ID) or changes one.
func (c *Client) PutFee(ctx context.Context, f Fee) (Fee, error) {
	var out Fee
	return out, c.estCall(ctx, http.MethodPost, "/v1/estimates/fees", f, &out)
}

// BillingIdentity reads the clinic's billing details; set is false when
// none are saved.
func (c *Client) BillingIdentity(ctx context.Context) (BillingIdentity, bool, error) {
	var out struct {
		Set      bool            `json:"set"`
		Identity BillingIdentity `json:"identity"`
	}
	err := c.estCall(ctx, http.MethodGet, "/v1/estimates/billing-identity", nil, &out)
	return out.Identity, out.Set, err
}

// PutBillingIdentity saves the clinic's billing details.
func (c *Client) PutBillingIdentity(ctx context.Context, b BillingIdentity) error {
	return c.estCall(ctx, http.MethodPost, "/v1/estimates/billing-identity", b, nil)
}

// ClinicianBilling reads one clinician's billing details.
func (c *Client) ClinicianBilling(ctx context.Context, userID string) (ClinicianBilling, bool, error) {
	var out struct {
		Set     bool             `json:"set"`
		Billing ClinicianBilling `json:"billing"`
	}
	err := c.estCall(ctx, http.MethodGet, "/v1/estimates/clinicians/"+url.PathEscape(userID)+"/billing", nil, &out)
	return out.Billing, out.Set, err
}

// PutClinicianBilling saves one clinician's billing details.
func (c *Client) PutClinicianBilling(ctx context.Context, b ClinicianBilling) error {
	return c.estCall(ctx, http.MethodPost, "/v1/estimates/clinicians/"+url.PathEscape(b.UserID)+"/billing", b, nil)
}

// SelfPay reads whether a client pays for themself; set is false when no
// one has said, which counts as self-pay.
func (c *Client) SelfPay(ctx context.Context, clientID string) (selfPay, set bool, err error) {
	var out struct {
		SelfPay bool `json:"self_pay"`
		Set     bool `json:"set"`
	}
	err = c.estCall(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/self-pay", nil, &out)
	return out.SelfPay, out.Set, err
}

// SetSelfPay records whether a client pays for themself.
func (c *Client) SetSelfPay(ctx context.Context, clientID string, selfPay bool) error {
	return c.estCall(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/self-pay",
		map[string]bool{"self_pay": selfPay}, nil)
}

// Estimates lists a client's estimates, newest first.
func (c *Client) Estimates(ctx context.Context, clientID string) ([]Estimate, error) {
	var out []Estimate
	return out, c.estCall(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/estimates", nil, &out)
}

// IssueEstimate issues an estimate for a client.
func (c *Client) IssueEstimate(ctx context.Context, clientID string, in NewEstimate) (Estimate, error) {
	var out Estimate
	return out, c.estCall(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/estimates", in, &out)
}

// Superbills lists a client's superbills, newest first.
func (c *Client) Superbills(ctx context.Context, clientID string) ([]Superbill, error) {
	var out []Superbill
	return out, c.estCall(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/superbills", nil, &out)
}

// IssueSuperbill issues a superbill for a client.
func (c *Client) IssueSuperbill(ctx context.Context, clientID string, in NewSuperbill) (Superbill, error) {
	var out Superbill
	return out, c.estCall(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/superbills", in, &out)
}

// EstimatesDue lists the self-pay bookings that still need an estimate.
func (c *Client) EstimatesDue(ctx context.Context) ([]EstimateDue, error) {
	var out []EstimateDue
	return out, c.estCall(ctx, http.MethodGet, "/v1/estimates/due", nil, &out)
}

// EstimatePage returns an issued estimate's page, exactly as issued.
func (c *Client) EstimatePage(ctx context.Context, id string) ([]byte, error) {
	return c.page(ctx, "/v1/estimates/"+url.PathEscape(id)+"/page")
}

// SuperbillPage returns an issued superbill's page, exactly as issued.
func (c *Client) SuperbillPage(ctx context.Context, id string) ([]byte, error) {
	return c.page(ctx, "/v1/superbills/"+url.PathEscape(id)+"/page")
}

func (c *Client) page(ctx context.Context, route string) ([]byte, error) {
	if c.token == "" {
		return nil, ErrNotSignedIn
	}
	resp, err := c.do(ctx, http.MethodGet, route, nil, true)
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
		return nil, reasonError(resp, data)
	}
	return data, nil
}

func reasonError(resp *http.Response, data []byte) error {
	var e struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(data, &e)
	api := &APIError{Status: resp.StatusCode, Code: e.Error}
	if e.Reason == "" {
		return api
	}
	return &ReasonError{APIError: api, Reason: e.Reason}
}
