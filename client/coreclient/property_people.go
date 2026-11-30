//go:build !assembly || m_property

package coreclient

import (
	"context"
	"net/http"
	"net/url"
)

// The property module's residents, leases and lease ledgers, as the office
// sees them. All of it is P1: never log it.

// PropertyResident is a resident. An erased former resident reads as
// "Former resident" with no contact details.
type PropertyResident struct {
	ID        string `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	EmailOK   bool   `json:"email_ok"`
	SMSOK     bool   `json:"sms_ok"`
	Archived  bool   `json:"archived"`
	Erased    bool   `json:"erased"`
}

func residentBody(r PropertyResident) map[string]any {
	return map[string]any{"first_name": r.FirstName, "last_name": r.LastName, "email": r.Email, "phone": r.Phone,
		"email_ok": r.EmailOK, "sms_ok": r.SMSOK, "archived": r.Archived}
}

// PropertyResidents lists the business's residents.
func (c *Client) PropertyResidents(ctx context.Context) ([]PropertyResident, error) {
	var out []PropertyResident
	return out, c.call(ctx, http.MethodGet, "/v1/property/residents", nil, nil, &out)
}

// CreatePropertyResident adds a resident.
func (c *Client) CreatePropertyResident(ctx context.Context, r PropertyResident) (PropertyResident, error) {
	var out PropertyResident
	b := residentBody(r)
	delete(b, "archived")
	return out, c.call(ctx, http.MethodPost, "/v1/property/residents", b, nil, &out)
}

// UpdatePropertyResident saves a resident's details, or archives them.
func (c *Client) UpdatePropertyResident(ctx context.Context, r PropertyResident) (PropertyResident, error) {
	var out PropertyResident
	return out, c.call(ctx, http.MethodPost, "/v1/property/residents/"+url.PathEscape(r.ID), residentBody(r), nil, &out)
}

// PropertyLease is a lease on a unit. Dates are "YYYY-MM-DD"; End is empty
// for month to month.
type PropertyLease struct {
	ID           string   `json:"id"`
	UnitID       string   `json:"unit_id"`
	ResidentIDs  []string `json:"resident_ids"`
	Start        string   `json:"start"`
	End          string   `json:"end,omitempty"`
	RentCents    int64    `json:"rent_cents"`
	DepositCents int64    `json:"deposit_cents"`
	DueDay       int      `json:"due_day"`
	Status       string   `json:"status"` // draft, active or ended
	EndedOn      string   `json:"ended_on,omitempty"`
}

// PropertyLeases lists every lease.
func (c *Client) PropertyLeases(ctx context.Context) ([]PropertyLease, error) {
	var out []PropertyLease
	return out, c.call(ctx, http.MethodGet, "/v1/property/leases", nil, nil, &out)
}

// GetPropertyLease reads one lease.
func (c *Client) GetPropertyLease(ctx context.Context, id string) (PropertyLease, error) {
	var out PropertyLease
	return out, c.call(ctx, http.MethodGet, "/v1/property/leases/"+url.PathEscape(id), nil, nil, &out)
}

// CreatePropertyLease saves a draft lease.
func (c *Client) CreatePropertyLease(ctx context.Context, l PropertyLease) (PropertyLease, error) {
	var out PropertyLease
	in := map[string]any{"unit_id": l.UnitID, "resident_ids": l.ResidentIDs, "start": l.Start, "end": l.End,
		"rent_cents": l.RentCents, "deposit_cents": l.DepositCents, "due_day": l.DueDay}
	return out, c.call(ctx, http.MethodPost, "/v1/property/leases", in, nil, &out)
}

// ActivatePropertyLease starts a draft lease.
func (c *Client) ActivatePropertyLease(ctx context.Context, id string) (PropertyLease, error) {
	var out PropertyLease
	return out, c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(id)+"/activate", map[string]string{}, nil, &out)
}

// EndPropertyLease ends an active lease on a date ("YYYY-MM-DD").
func (c *Client) EndPropertyLease(ctx context.Context, id, on string) (PropertyLease, error) {
	var out PropertyLease
	return out, c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(id)+"/end", map[string]string{"on": on}, nil, &out)
}

// LeaseCharge is one charge on a lease's ledger.
type LeaseCharge struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // rent, late_fee, deposit, fee or adjustment
	Period      string `json:"period,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	DueOn       string `json:"due_on"`
	Voided      bool   `json:"voided"`
}

// LeasePayment is one payment on a lease's ledger.
type LeasePayment struct {
	ID            string `json:"id"`
	ResidentID    string `json:"resident_id,omitempty"`
	AmountCents   int64  `json:"amount_cents"`
	Method        string `json:"method"`
	Status        string `json:"status"`
	RefundedCents int64  `json:"refunded_cents"`
}

// LeaseLedger is a lease's charges, payments and what is owed (a negative
// balance is a credit).
type LeaseLedger struct {
	Charges      []LeaseCharge  `json:"charges"`
	Payments     []LeasePayment `json:"payments"`
	BalanceCents int64          `json:"balance_cents"`
}

// PropertyLedger reads a lease's ledger.
func (c *Client) PropertyLedger(ctx context.Context, leaseID string) (LeaseLedger, error) {
	var out LeaseLedger
	return out, c.call(ctx, http.MethodGet, "/v1/property/leases/"+url.PathEscape(leaseID)+"/ledger", nil, nil, &out)
}

// AddLeaseCharge posts a charge to a lease, due on dueOn ("YYYY-MM-DD").
func (c *Client) AddLeaseCharge(ctx context.Context, leaseID, kind string, cents int64, dueOn string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/charges",
		map[string]any{"kind": kind, "amount_cents": cents, "due_on": dueOn}, nil, nil)
}

// VoidLeaseCharge voids a charge. Admin only.
func (c *Client) VoidLeaseCharge(ctx context.Context, chargeID string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/charges/"+url.PathEscape(chargeID)+"/void", map[string]string{}, nil, nil)
}

// RecordLeasePayment records a cash or check payment on a lease.
func (c *Client) RecordLeasePayment(ctx context.Context, leaseID, residentID string, cents int64, method string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/payments",
		map[string]any{"resident_id": residentID, "amount_cents": cents, "method": method}, nil, nil)
}

// DepositItem is one itemized deduction from a deposit.
type DepositItem struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	AmountCents int64  `json:"amount_cents"`
	Voided      bool   `json:"voided"`
}

// DepositStatement is a lease's move-out deposit statement. ResultCents
// above zero is a refund due, below zero still owed; SettledOn is empty
// until the administrator settles it.
type DepositStatement struct {
	Lease           PropertyLease `json:"lease"`
	Items           []DepositItem `json:"items"`
	HeldCents       int64         `json:"held_cents"`
	DeductionsCents int64         `json:"deductions_cents"`
	BalanceCents    int64         `json:"balance_cents"`
	ResultCents     int64         `json:"result_cents"`
	SettledOn       string        `json:"settled_on,omitempty"`
}

// PropertyDeposit reads a lease's deposit statement.
func (c *Client) PropertyDeposit(ctx context.Context, leaseID string) (DepositStatement, error) {
	var out DepositStatement
	return out, c.call(ctx, http.MethodGet, "/v1/property/leases/"+url.PathEscape(leaseID)+"/deposit", nil, nil, &out)
}

// AddDepositItem adds a deduction to a lease's deposit statement.
func (c *Client) AddDepositItem(ctx context.Context, leaseID, description string, cents int64) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/deposit/items",
		map[string]any{"description": description, "amount_cents": cents}, nil, nil)
}

// VoidDepositItem takes a deduction off before settlement.
func (c *Client) VoidDepositItem(ctx context.Context, itemID string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/deposit-items/"+url.PathEscape(itemID)+"/void", map[string]string{}, nil, nil)
}

// SettleDeposit settles an ended lease's deposit on a date. Admin only.
func (c *Client) SettleDeposit(ctx context.Context, leaseID, on string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/deposit/settle", map[string]string{"on": on}, nil, nil)
}

// RecordDepositRefund records that the refund due was sent. Admin only.
func (c *Client) RecordDepositRefund(ctx context.Context, leaseID, on string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/deposit/refund", map[string]string{"on": on}, nil, nil)
}
