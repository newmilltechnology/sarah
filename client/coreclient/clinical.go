//go:build !assembly || m_clinical

package coreclient

import (
	"context"
	"net/http"
	"net/url"
)

// The clinical layer's part of the API client: notes and the care team.

// Notes lists a client's notes, oldest first.
func (c *Client) Notes(ctx context.Context, clientID string) ([]Note, error) {
	var out []Note
	return out, c.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/notes", nil, nil, &out)
}

// WriteNote saves a note (kind "session", or "addendum" with amends) and
// returns its id. sessionDate is YYYY-MM-DD.
func (c *Client) WriteNote(ctx context.Context, clientID, kind, amends, sessionDate, body string) (string, error) {
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/notes",
		map[string]string{"kind": kind, "amends_note_id": amends, "session_date": sessionDate, "body": body}, nil, &out)
}

// CareTeam lists a client's care team, pending members included.
func (c *Client) CareTeam(ctx context.Context, clientID string) ([]Member, error) {
	var out []Member
	return out, c.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/care-team", nil, nil, &out)
}

// AddToCareTeam puts a clinician on a client's care team.
func (c *Client) AddToCareTeam(ctx context.Context, clientID, clinicianID string) (string, error) {
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/care-team",
		map[string]string{"clinician_id": clinicianID}, nil, &out)
}

// EndCareTeam ends a membership.
func (c *Client) EndCareTeam(ctx context.Context, memberID string) error {
	return c.call(ctx, http.MethodPost, "/v1/care-team/end", map[string]string{"member_id": memberID}, nil, nil)
}

// PendingCareTeam lists care-team changes whose record is not yet in the
// audit chain.
func (c *Client) PendingCareTeam(ctx context.Context) ([]Member, error) {
	var out []Member
	return out, c.call(ctx, http.MethodGet, "/v1/care-team/pending", nil, nil, &out)
}
