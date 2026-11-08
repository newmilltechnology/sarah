package coreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	maxRequestBytes  = 4096
	maxResponseBytes = 64 << 10
)

// Client talks to the core server's desktop auth routes. It is safe for use
// by one goroutine at a time; it is not safe for concurrent use.
type Client struct {
	baseURL string
	hc      *http.Client
	token   string
}

// Me is the signed-in user as reported by GET /v1/me.
type Me struct {
	UserID      string `json:"user_id"`
	TenantID    string `json:"tenant_id"`
	Role        string `json:"role"`
	DisplayName string `json:"display_name"`
}

// APIError is a non-2xx answer from the server. Code is the server's "error"
// field when the body parses, otherwise it is empty.
type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("coreclient: server error %d %s", e.Status, e.Code)
}

// ErrNotSignedIn is returned when a route that needs a session is called
// without a stored token.
var ErrNotSignedIn = errors.New("coreclient: not signed in")

// New validates the base URL and returns a client. The URL must be HTTPS,
// have a host, and have no path except "" or "/". A nil hc uses a default
// client with a 15-second timeout.
func New(baseURL string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, errors.New("coreclient: invalid base URL")
	}
	if u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("coreclient: invalid base URL")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		baseURL: u.Scheme + "://" + u.Host,
		hc:      hc,
	}, nil
}

type loginRequest struct {
	TenantID string `json:"tenant_id"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginResponse struct {
	Token       string `json:"token"`
	MFARequired bool   `json:"mfa_required"`
}

type mfaRequest struct {
	Code string `json:"code"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func marshalRequest(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("coreclient: encode request: %w", err)
	}
	if len(b) > maxRequestBytes {
		return nil, errors.New("coreclient: request body too large")
	}
	return b, nil
}

func (c *Client) do(ctx context.Context, method, route string, body []byte, bearer bool) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+route, r)
	if err != nil {
		return nil, fmt.Errorf("coreclient: %s: %w", route, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("coreclient: %s: %w", route, err)
	}
	return resp, nil
}

func readBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("coreclient: read response: %w", err)
	}
	if len(b) > maxResponseBytes {
		return nil, errors.New("coreclient: response body too large")
	}
	return b, nil
}

func is2xx(status int) bool {
	return status >= 200 && status < 300
}

func newAPIError(resp *http.Response, body []byte) *APIError {
	var e errorResponse
	_ = json.Unmarshal(body, &e)
	return &APIError{Status: resp.StatusCode, Code: e.Error}
}

// Login signs in. On success the token is kept inside the Client and is not
// returned or exposed.
func (c *Client) Login(ctx context.Context, tenantID, email, password string) (mfaRequired bool, err error) {
	c.token = ""
	body, err := marshalRequest(loginRequest{
		TenantID: tenantID,
		Email:    email,
		Password: password,
	})
	if err != nil {
		return false, err
	}
	resp, err := c.do(ctx, http.MethodPost, "/v1/login", body, false)
	if err != nil {
		return false, err
	}
	data, err := readBody(resp)
	if err != nil {
		return false, err
	}
	if !is2xx(resp.StatusCode) {
		return false, newAPIError(resp, data)
	}
	var out loginResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return false, errors.New("coreclient: login: invalid response")
	}
	if out.Token == "" {
		c.token = ""
		return false, errors.New("coreclient: login: missing token")
	}
	c.token = out.Token
	return out.MFARequired, nil
}

// VerifyMFA verifies the MFA code for the current session.
func (c *Client) VerifyMFA(ctx context.Context, code string) error {
	if c.token == "" {
		return ErrNotSignedIn
	}
	body, err := marshalRequest(mfaRequest{Code: code})
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, "/v1/mfa/verify", body, true)
	if err != nil {
		return err
	}
	data, err := readBody(resp)
	if err != nil {
		return err
	}
	if !is2xx(resp.StatusCode) {
		return newAPIError(resp, data)
	}
	return nil
}

// Me returns the signed-in user's details.
func (c *Client) Me(ctx context.Context) (Me, error) {
	if c.token == "" {
		return Me{}, ErrNotSignedIn
	}
	resp, err := c.do(ctx, http.MethodGet, "/v1/me", nil, true)
	if err != nil {
		return Me{}, err
	}
	data, err := readBody(resp)
	if err != nil {
		return Me{}, err
	}
	if !is2xx(resp.StatusCode) {
		return Me{}, newAPIError(resp, data)
	}
	var out Me
	if err := json.Unmarshal(data, &out); err != nil {
		return Me{}, errors.New("coreclient: me: invalid response")
	}
	if out.UserID == "" || out.TenantID == "" || out.Role == "" || out.DisplayName == "" {
		return Me{}, errors.New("coreclient: me: missing required fields")
	}
	return out, nil
}

// Logout clears the stored token whatever the server answers.
func (c *Client) Logout(ctx context.Context) error {
	if c.token == "" {
		return ErrNotSignedIn
	}
	defer func() {
		c.token = ""
	}()
	resp, err := c.do(ctx, http.MethodPost, "/v1/logout", nil, true)
	if err != nil {
		return err
	}
	data, err := readBody(resp)
	if err != nil {
		return err
	}
	if !is2xx(resp.StatusCode) {
		return newAPIError(resp, data)
	}
	return nil
}
