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
	UserID        string            `json:"user_id"`
	TenantID      string            `json:"tenant_id"`
	Role          string            `json:"role"`
	DisplayName   string            `json:"display_name"`
	Build         string            `json:"build"`          // "clinic" or "property"
	Words         map[string]string `json:"words"`          // what the build calls its customers: one, many, former, inactive; empty without the customers module
	CustomerWrite bool              `json:"customer_write"` // whether the role may create customers and edit their contact details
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

// switchNames are the seven security switches, in the order Switches
// returns them. The window keeps its own list rather than importing the
// server's switches package.
var switchNames = [...]string{
	"mfa", "idle_logoff", "audit_reads", "min_necessary",
	"break_glass_review", "retention", "notification_content",
}

// errInvalidSwitches is returned for any switches answer that does not
// decode exactly.
var errInvalidSwitches = errors.New("coreclient: switches: invalid response")

// Switches is the clinic's security switch settings as reported by GET
// /v1/admin/switches. It is read-only: the client has no way to change a
// switch.
type Switches struct {
	HIPAACovered bool
	Levels       []SwitchLevel
}

// SwitchLevel is one switch: Lower is true when the clinic has lowered it
// from the full setting.
type SwitchLevel struct {
	Name  string
	Lower bool
}

// Switches returns the clinic's security switches. Only an admin who has
// passed MFA may read them; anyone else gets an *APIError (401 or 403).
// Levels come back in a fixed order: mfa, idle_logoff, audit_reads,
// min_necessary, break_glass_review, retention, notification_content.
func (c *Client) Switches(ctx context.Context) (Switches, error) {
	if c.token == "" {
		return Switches{}, ErrNotSignedIn
	}
	resp, err := c.do(ctx, http.MethodGet, "/v1/admin/switches", nil, true)
	if err != nil {
		return Switches{}, err
	}
	data, err := readBody(resp)
	if err != nil {
		return Switches{}, err
	}
	if !is2xx(resp.StatusCode) {
		return Switches{}, newAPIError(resp, data)
	}
	return decodeSwitches(data)
}

// decodeSwitches decodes a switches answer strictly: one JSON object with a
// boolean "hipaa_covered" and a "switches" object holding exactly the seven
// names, each the string "full" or "lower" (the server's encoding of a
// level). Anything else is errInvalidSwitches, with no partial result.
func decodeSwitches(data []byte) (Switches, error) {
	var top map[string]json.RawMessage
	if err := decodeOne(data, &top); err != nil || top == nil {
		return Switches{}, errInvalidSwitches
	}
	var hipaa *bool
	rawHIPAA, ok := top["hipaa_covered"]
	if !ok || decodeOne(rawHIPAA, &hipaa) != nil || hipaa == nil {
		return Switches{}, errInvalidSwitches
	}
	var levels map[string]json.RawMessage
	rawLevels, ok := top["switches"]
	if !ok || decodeOne(rawLevels, &levels) != nil || len(levels) != len(switchNames) {
		return Switches{}, errInvalidSwitches
	}
	out := Switches{HIPAACovered: *hipaa, Levels: make([]SwitchLevel, 0, len(switchNames))}
	for _, name := range switchNames {
		raw, ok := levels[name]
		if !ok {
			return Switches{}, errInvalidSwitches
		}
		var level *string
		if decodeOne(raw, &level) != nil || level == nil {
			return Switches{}, errInvalidSwitches
		}
		switch *level {
		case "full":
			out.Levels = append(out.Levels, SwitchLevel{Name: name})
		case "lower":
			out.Levels = append(out.Levels, SwitchLevel{Name: name, Lower: true})
		default:
			return Switches{}, errInvalidSwitches
		}
	}
	return out, nil
}

// decodeOne decodes exactly one JSON value from data into v, refusing
// duplicate object keys at the top of the value and any trailing data.
func decodeOne(data []byte, v any) error {
	if err := noDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("coreclient: trailing data")
	}
	return nil
}

// noDuplicateKeys refuses a JSON object that names one key twice; other
// values pass.
func noDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		if seen[key] {
			return errors.New("coreclient: duplicate key")
		}
		seen[key] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return err
		}
	}
	return nil
}
