//go:build !assembly || m_portal

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The client portal's staff calls (/v1/portal/...). The server mounts them
// only while the portal is on; when it is off they answer 404.

// PortalBookingRequest is a request from the public booking page. The
// requester's name and contact are personal data: never log them.
type PortalBookingRequest struct {
	ID                string     `json:"id"`
	StaffID           string     `json:"staff_id"`
	AppointmentTypeID string     `json:"appointment_type_id"`
	Start             time.Time  `json:"start"`
	End               time.Time  `json:"end"`
	RequesterName     string     `json:"requester_name"`
	RequesterContact  string     `json:"requester_contact"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	DecidedAt         *time.Time `json:"decided_at,omitempty"`
	AppointmentID     string     `json:"appointment_id,omitempty"`
}

// RevokePortalLink closes a link for good.
func (c *Client) RevokePortalLink(ctx context.Context, linkID string) error {
	return c.call(ctx, http.MethodPost, "/v1/portal/links/"+url.PathEscape(linkID)+"/revoke", map[string]string{}, nil, nil)
}

// PortalBookingRequests lists booking requests with a status ("" for all).
func (c *Client) PortalBookingRequests(ctx context.Context, status string) ([]PortalBookingRequest, error) {
	var out []PortalBookingRequest
	route := "/v1/portal/booking-requests"
	if status != "" {
		route += "?status=" + url.QueryEscape(status)
	}
	return out, c.call(ctx, http.MethodGet, route, nil, nil, &out)
}

// ConfirmPortalBooking confirms a request for an existing customer, booking the
// appointment. A 409 means the slot is no longer open (or the request was
// decided already).
func (c *Client) ConfirmPortalBooking(ctx context.Context, id, customerID string) (PortalBookingRequest, error) {
	var out PortalBookingRequest
	return out, c.call(ctx, http.MethodPost, "/v1/portal/booking-requests/"+url.PathEscape(id)+"/confirm",
		map[string]string{"customer_id": customerID}, nil, &out)
}

// DeclinePortalBooking declines a request.
func (c *Client) DeclinePortalBooking(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/v1/portal/booking-requests/"+url.PathEscape(id)+"/decline", map[string]string{}, nil, nil)
}
