//go:build !assembly || m_property

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The property module's office calls (/v1/property/...). Money is whole
// cents in US dollars; dates are "YYYY-MM-DD".

// Property is one building or site.
type Property struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Street     string    `json:"street"`
	City       string    `json:"city"`
	Region     string    `json:"region"`
	PostalCode string    `json:"postal_code"`
	Kind       string    `json:"kind"` // residential or commercial
	Archived   bool      `json:"archived"`
	CreatedAt  time.Time `json:"created_at"`
}

// PropertyUnit is one rentable unit of a property.
type PropertyUnit struct {
	ID              string `json:"id"`
	PropertyID      string `json:"property_id"`
	Label           string `json:"label"`
	Bedrooms        int    `json:"bedrooms"`
	Bathrooms       int    `json:"bathrooms"`
	HalfBaths       int    `json:"half_baths"`
	SquareFeet      int    `json:"square_feet"`
	MarketRentCents int64  `json:"market_rent_cents"`
	Status          string `json:"status"` // vacant, occupied or offline
}

// PropertyDetail is a property with its units.
type PropertyDetail struct {
	Property Property       `json:"property"`
	Units    []PropertyUnit `json:"units"`
}

// MaintenanceRequest is a repair job on a unit. P1: never log it.
type MaintenanceRequest struct {
	ID               string    `json:"id"`
	UnitID           string    `json:"unit_id"`
	ResidentID       string    `json:"resident_id,omitempty"`
	Category         string    `json:"category"`
	Priority         string    `json:"priority"`
	Summary          string    `json:"summary"`
	Details          string    `json:"details"`
	Status           string    `json:"status"`
	ScheduledFor     string    `json:"scheduled_for,omitempty"`
	ClosedAt         string    `json:"closed_at,omitempty"`
	Emergency        bool      `json:"emergency"`
	AssigneeUserID   string    `json:"assignee_user_id,omitempty"`
	AssigneeVendorID string    `json:"assignee_vendor_id,omitempty"`
	DeclineReason    string    `json:"decline_reason,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// NewMaintenanceRequest is what the office enters to open a request.
type NewMaintenanceRequest struct {
	UnitID    string `json:"unit_id"`
	Category  string `json:"category"`
	Priority  string `json:"priority"`
	Summary   string `json:"summary"`
	Details   string `json:"details"`
	Emergency bool   `json:"emergency"`
}

// Vendor is an approved outside company.
type Vendor struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Trade    string `json:"trade"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Archived bool   `json:"archived"`
}

// Properties lists the business's properties.
func (c *Client) Properties(ctx context.Context) ([]Property, error) {
	var out []Property
	return out, c.call(ctx, http.MethodGet, "/v1/property/properties", nil, nil, &out)
}

// CreateProperty adds a property.
func (c *Client) CreateProperty(ctx context.Context, p Property) (Property, error) {
	var out Property
	in := map[string]any{"name": p.Name, "street": p.Street, "city": p.City, "region": p.Region, "postal_code": p.PostalCode, "kind": p.Kind}
	return out, c.call(ctx, http.MethodPost, "/v1/property/properties", in, nil, &out)
}

// PropertyDetail reads a property with its units.
func (c *Client) PropertyDetail(ctx context.Context, id string) (PropertyDetail, error) {
	var out PropertyDetail
	return out, c.call(ctx, http.MethodGet, "/v1/property/properties/"+url.PathEscape(id), nil, nil, &out)
}

// CreateUnit adds a unit to a property.
func (c *Client) CreateUnit(ctx context.Context, propertyID string, u PropertyUnit) (PropertyUnit, error) {
	var out PropertyUnit
	in := map[string]any{"label": u.Label, "bedrooms": u.Bedrooms, "bathrooms": u.Bathrooms, "half_baths": u.HalfBaths,
		"square_feet": u.SquareFeet, "market_rent_cents": u.MarketRentCents, "status": u.Status}
	return out, c.call(ctx, http.MethodPost, "/v1/property/properties/"+url.PathEscape(propertyID)+"/units", in, nil, &out)
}

// MaintenanceRequests lists requests, newest first; not finished only when
// openOnly.
func (c *Client) MaintenanceRequests(ctx context.Context, openOnly bool) ([]MaintenanceRequest, error) {
	var out []MaintenanceRequest
	route := "/v1/property/requests"
	if openOnly {
		route += "?open=1"
	}
	return out, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// OpenMaintenanceRequest opens a request; it waits for approval unless it
// is an emergency.
func (c *Client) OpenMaintenanceRequest(ctx context.Context, in NewMaintenanceRequest) (MaintenanceRequest, error) {
	var out MaintenanceRequest
	return out, c.call(ctx, http.MethodPost, "/v1/property/requests", in, nil, &out)
}

// ApproveMaintenanceRequest approves a pending request and assigns it to a
// staff user or a vendor (one of the two).
func (c *Client) ApproveMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (MaintenanceRequest, error) {
	var out MaintenanceRequest
	return out, c.call(ctx, http.MethodPost, "/v1/property/requests/"+url.PathEscape(id)+"/approve",
		map[string]string{"user_id": userID, "vendor_id": vendorID}, nil, &out)
}

// AssignMaintenanceRequest gives an approved request to someone else.
func (c *Client) AssignMaintenanceRequest(ctx context.Context, id, userID, vendorID string) (MaintenanceRequest, error) {
	var out MaintenanceRequest
	return out, c.call(ctx, http.MethodPost, "/v1/property/requests/"+url.PathEscape(id)+"/assign",
		map[string]string{"user_id": userID, "vendor_id": vendorID}, nil, &out)
}

// DeclineMaintenanceRequest refuses a pending request with a reason the
// resident sees.
func (c *Client) DeclineMaintenanceRequest(ctx context.Context, id, reason string) (MaintenanceRequest, error) {
	var out MaintenanceRequest
	return out, c.call(ctx, http.MethodPost, "/v1/property/requests/"+url.PathEscape(id)+"/decline",
		map[string]string{"reason": reason}, nil, &out)
}

// MoveMaintenanceRequest moves a request to scheduled (with a date),
// in_progress, done or cancelled.
func (c *Client) MoveMaintenanceRequest(ctx context.Context, id, to, scheduledFor string) (MaintenanceRequest, error) {
	var out MaintenanceRequest
	in := map[string]string{"to": to}
	if scheduledFor != "" {
		in["scheduled_for"] = scheduledFor
	}
	return out, c.call(ctx, http.MethodPost, "/v1/property/requests/"+url.PathEscape(id)+"/move", in, nil, &out)
}

// Vendors lists the approved vendors, archived ones too.
func (c *Client) Vendors(ctx context.Context) ([]Vendor, error) {
	var out []Vendor
	return out, c.call(ctx, http.MethodGet, "/v1/property/vendors", nil, nil, &out)
}

// CreateVendor adds an approved vendor.
func (c *Client) CreateVendor(ctx context.Context, v Vendor) (Vendor, error) {
	var out Vendor
	in := map[string]any{"name": v.Name, "trade": v.Trade, "phone": v.Phone, "email": v.Email}
	return out, c.call(ctx, http.MethodPost, "/v1/property/vendors", in, nil, &out)
}

// UpdateVendor saves a vendor's details, or archives it.
func (c *Client) UpdateVendor(ctx context.Context, v Vendor) (Vendor, error) {
	var out Vendor
	in := map[string]any{"name": v.Name, "trade": v.Trade, "phone": v.Phone, "email": v.Email, "archived": v.Archived}
	return out, c.call(ctx, http.MethodPost, "/v1/property/vendors/"+url.PathEscape(v.ID), in, nil, &out)
}

// VendorMembers lists the ids of the vendor-role users linked to a vendor.
func (c *Client) VendorMembers(ctx context.Context, vendorID string) ([]string, error) {
	var out struct {
		UserIDs []string `json:"user_ids"`
	}
	err := c.call(ctx, http.MethodGet, "/v1/property/vendors/"+url.PathEscape(vendorID)+"/members", nil, nil, &out)
	return out.UserIDs, err
}

// AddVendorMember links a vendor-role user to a vendor, so they see its jobs.
func (c *Client) AddVendorMember(ctx context.Context, vendorID, userID string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/vendors/"+url.PathEscape(vendorID)+"/members",
		map[string]string{"user_id": userID}, nil, nil)
}

// RemoveVendorMember ends a vendor-role user's link to their vendor.
func (c *Client) RemoveVendorMember(ctx context.Context, userID string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/members/"+url.PathEscape(userID)+"/remove", map[string]string{}, nil, nil)
}

// ArrearsLease is the part of an ended lease the Arrears page shows.
type ArrearsLease struct {
	ID          string   `json:"id"`
	UnitID      string   `json:"unit_id"`
	ResidentIDs []string `json:"resident_ids"`
	EndedOn     string   `json:"ended_on"`
}

// Arrears is one ended lease that still owes.
type Arrears struct {
	Lease        ArrearsLease `json:"lease"`
	BalanceCents int64        `json:"balance_cents"`
}

// Arrears lists the ended leases that still owe. Admin only.
func (c *Client) Arrears(ctx context.Context) ([]Arrears, error) {
	var out []Arrears
	return out, c.call(ctx, http.MethodGet, "/v1/property/arrears", nil, nil, &out)
}

// WriteOffLease clears what an ended lease owes, dated on ("YYYY-MM-DD").
// Admin only.
func (c *Client) WriteOffLease(ctx context.Context, leaseID, on string) error {
	return c.call(ctx, http.MethodPost, "/v1/property/leases/"+url.PathEscape(leaseID)+"/write-off",
		map[string]string{"on": on}, nil, nil)
}
