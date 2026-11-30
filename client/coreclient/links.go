package coreclient

import (
	"context"
	"net/http"
	"net/url"
)

// Links of any purpose, closed through the portal's generic route; the
// forms module's sign links among them. Core: a build without the portal
// answers 404.

// RevokePortalLink closes a link for good.
func (c *Client) RevokePortalLink(ctx context.Context, linkID string) error {
	return c.call(ctx, http.MethodPost, "/v1/portal/links/"+url.PathEscape(linkID)+"/revoke", map[string]string{}, nil, nil)
}
