//go:build !assembly || m_videovisits

package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// The video visit staff calls (/v1/videovisits/...). The server mounts them
// while it runs the client portal; when it does not, they answer 404.

// Visit is a video visit as the clinician sees it. GuestLink is the client's
// single-use link: the server returns it once, from OpenVisit. Show it once
// and keep it nowhere.
type Visit struct {
	ID            string            `json:"id"`
	AppointmentID string            `json:"appointmentId"`
	Status        string            `json:"status"`
	ICEServers    []json.RawMessage `json:"iceServers"`
	GuestLink     string            `json:"guestLink,omitempty"`
}

// OpenVisit opens the video visit of an appointment.
func (c *Client) OpenVisit(ctx context.Context, appointmentID string) (Visit, error) {
	var out Visit
	return out, c.call(ctx, http.MethodPost, "/v1/videovisits/visits", map[string]string{"appointmentId": appointmentID}, nil, &out)
}

// GetVisit reads a visit.
func (c *Client) GetVisit(ctx context.Context, id string) (Visit, error) {
	var out Visit
	return out, c.call(ctx, http.MethodGet, "/v1/videovisits/visits/"+url.PathEscape(id), nil, nil, &out)
}

// FindVisit returns the appointment's open visit, without the client's
// link; the server answers 404 when there is none, or when it is not the
// caller's.
func (c *Client) FindVisit(ctx context.Context, appointmentID string) (Visit, error) {
	var out Visit
	return out, c.call(ctx, http.MethodGet, "/v1/videovisits/visits?appointment_id="+url.QueryEscape(appointmentID), nil, nil, &out)
}

// AdmitVisit lets the waiting client in.
func (c *Client) AdmitVisit(ctx context.Context, id string) (Visit, error) {
	var out Visit
	return out, c.call(ctx, http.MethodPost, "/v1/videovisits/visits/"+url.PathEscape(id)+"/admit", map[string]string{}, nil, &out)
}

// EndVisit ends the visit, or cancels it if it never started.
func (c *Client) EndVisit(ctx context.Context, id string) (Visit, error) {
	var out Visit
	return out, c.call(ctx, http.MethodPost, "/v1/videovisits/visits/"+url.PathEscape(id)+"/end", map[string]string{}, nil, &out)
}

// VisitSignal passes one signaling message (an offer, an ICE candidate or a
// bye) to the client. msg is passed on as it is; it is never logged.
func (c *Client) VisitSignal(ctx context.Context, id string, msg json.RawMessage) error {
	if !json.Valid(msg) {
		return errors.New("coreclient: signal is not JSON")
	}
	return c.call(ctx, http.MethodPost, "/v1/videovisits/visits/"+url.PathEscape(id)+"/signal", nil, msg, nil)
}

// VisitEvents opens the visit's event stream (server-sent events). It runs
// without the client's overall timeout, until ctx ends or the server closes
// it; the caller closes the body.
func (c *Client) VisitEvents(ctx context.Context, id string) (io.ReadCloser, error) {
	if c.token == "" {
		return nil, ErrNotSignedIn
	}
	route := "/v1/videovisits/visits/" + url.PathEscape(id) + "/events"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+route, nil)
	if err != nil {
		return nil, fmt.Errorf("coreclient: %s: %w", route, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	stream := *c.hc
	stream.Timeout = 0
	resp, err := stream.Do(req)
	if err != nil {
		return nil, fmt.Errorf("coreclient: %s: %w", route, err)
	}
	if !is2xx(resp.StatusCode) {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		return nil, newAPIError(resp, b)
	}
	return resp.Body, nil
}
