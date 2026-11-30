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

// PortalFormField is one question of an intake form.
type PortalFormField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty"`
}

// PortalForm is one version of a clinic's intake form.
type PortalForm struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Version int               `json:"version"`
	Fields  []PortalFormField `json:"fields"`
}

// PortalLink is a link just made. Path and URL carry its token: the server
// shows them once; show them once and keep them nowhere.
type PortalLink struct {
	LinkID    string    `json:"link_id"`
	ClientID  string    `json:"client_id"`
	FormID    string    `json:"form_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Path      string    `json:"path"`
	URL       string    `json:"url"`
}

// PortalLinkStatus is a link as staff see it later: never its token.
type PortalLinkStatus struct {
	LinkID    string    `json:"link_id"`
	ClientID  string    `json:"client_id"`
	FormID    string    `json:"form_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	State     string    `json:"state"` // open, used, locked, revoked or expired
	// PublicOn is whether the server runs the portal's public pages, so an
	// open link can be reached. Nil when the server does not say (an older
	// server): taken as on.
	PublicOn *bool `json:"public_on,omitempty"`
}

// PortalSubmissionStatus is a submission without its answers.
type PortalSubmissionStatus struct {
	ID          string    `json:"id"`
	ClientID    string    `json:"client_id"`
	FormID      string    `json:"form_id"`
	FormVersion int       `json:"form_version"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// PortalSubmission is a submission with its answers, by field key. PHI:
// never log it.
type PortalSubmission struct {
	PortalSubmissionStatus
	Answers map[string]string `json:"answers"`
}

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

// PortalForms lists the clinic's intake forms. A 404 means the portal is off.
func (c *Client) PortalForms(ctx context.Context) ([]PortalForm, error) {
	var out []PortalForm
	return out, c.call(ctx, http.MethodGet, "/v1/portal/forms", nil, nil, &out)
}

// MakePortalLink makes an intake link for a client to a form. days zero is
// the clinic's default lifetime.
func (c *Client) MakePortalLink(ctx context.Context, clientID, formID string, days int) (PortalLink, error) {
	var out PortalLink
	in := map[string]any{"form_id": formID}
	if days > 0 {
		in["lifetime_days"] = days
	}
	return out, c.call(ctx, http.MethodPost, "/v1/portal/clients/"+url.PathEscape(clientID)+"/links", in, nil, &out)
}

// PortalLinks lists a client's links, without tokens.
func (c *Client) PortalLinks(ctx context.Context, clientID string) ([]PortalLinkStatus, error) {
	var out []PortalLinkStatus
	return out, c.call(ctx, http.MethodGet, "/v1/portal/clients/"+url.PathEscape(clientID)+"/links", nil, nil, &out)
}

// RevokePortalLink closes a link for good.
func (c *Client) RevokePortalLink(ctx context.Context, linkID string) error {
	return c.call(ctx, http.MethodPost, "/v1/portal/links/"+url.PathEscape(linkID)+"/revoke", map[string]string{}, nil, nil)
}

// PortalSubmissions lists a client's submissions, without answers.
func (c *Client) PortalSubmissions(ctx context.Context, clientID string) ([]PortalSubmissionStatus, error) {
	var out []PortalSubmissionStatus
	return out, c.call(ctx, http.MethodGet, "/v1/portal/clients/"+url.PathEscape(clientID)+"/submissions", nil, nil, &out)
}

// PortalSubmission reads one submission with its answers.
func (c *Client) PortalSubmission(ctx context.Context, id string) (PortalSubmission, error) {
	var out PortalSubmission
	return out, c.call(ctx, http.MethodGet, "/v1/portal/submissions/"+url.PathEscape(id), nil, nil, &out)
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
