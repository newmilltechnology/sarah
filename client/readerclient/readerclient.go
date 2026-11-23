// Package readerclient is the Go client of New Mill's scan reader service
// (Work Order 000184's newmill-reader, app/newmill_app/service.py and
// service_http.py, read only to this lane). Bedstone's window uses it to
// operate the scanner on a server (Nicky, 2026-11-23); Bedstone's own
// server never calls it.
//
// It speaks HTTPS only and pins the reader's certificate by the SHA-256 of
// its DER bytes: the reader's certificate is made at install, so no CA
// vouches for it, and any other certificate is refused. The device key rides
// in the Authorization header and nowhere else: it is never in an error, a
// log or a String. Errors are a fixed Code, never the reader's own words.
//
// Standard library only, and no import of Bedstone's packages.
package readerclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The reader service's limits (V: service.py LIMIT and NAME_MAX).
const (
	MaxPage     = 64 << 20
	MaxName     = 200
	maxText     = 8 << 20 // the text answer read at most; far above any page's text
	callTimeout = 2 * time.Minute
)

// Code is why a call failed. It is all an error carries.
type Code string

const (
	Unreachable Code = "unreachable" // no connection, or a time-out
	BadCert     Code = "cert"        // the certificate is not the pinned one
	Refused     Code = "refused"     // 400, 401, 403 or 500: the reader said no
	TooLarge    Code = "too_large"   // over 64 MiB, here or at the reader (413)
	NotKnown    Code = "not_known"   // 404: the reader holds no such page
	BadAnswer   Code = "bad_answer"  // an answer the service never gives
)

// Error is a failed call: its Code only.
type Error struct{ Code Code }

func (e *Error) Error() string { return "readerclient: " + string(e.Code) }

// CodeOf is err's Code, or "" when err is not an *Error.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func fail(c Code) error { return &Error{Code: c} }

// State is what a page's post answered.
type State int

const (
	Queued      State = iota + 1 // 202: taken, waiting or reading
	AlreadyRead                  // 200: the reader had read it before
)

// Config is how to reach one reader.
type Config struct {
	BaseURL    string // "https://<host>:<port>/reader/v1/"
	CertSHA256 string // 64 lower-case hex: SHA-256 of the certificate's DER
	Key        string // 64 lower-case hex: this device's key
}

// String hides the key.
func (c Config) String() string { return "readerclient.Config{" + c.BaseURL + "}" }

// GoString hides the key.
func (c Config) GoString() string { return c.String() }

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ErrConfig is returned by New for a config it will not use.
var ErrConfig = errors.New("readerclient: bad config")

// Client is one reader's client. It is safe for concurrent use.
type Client struct {
	base *url.URL
	key  string
	http *http.Client
}

// String hides the key.
func (c *Client) String() string { return "readerclient.Client{" + c.base.String() + "}" }

// New checks cfg and returns its client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!strings.HasSuffix(u.Path, "/reader/v1/") {
		return nil, ErrConfig
	}
	if !hex64.MatchString(cfg.CertSHA256) || !hex64.MatchString(cfg.Key) {
		return nil, ErrConfig
	}
	pin, _ := hex.DecodeString(cfg.CertSHA256)
	tlsConf := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The chain is checked below, by pin, in place of a CA.
		InsecureSkipVerify: true, //nolint:gosec // pinned in VerifyConnection
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fail(BadCert)
			}
			got := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(got[:], pin) != 1 {
				return fail(BadCert)
			}
			return nil
		},
	}
	tr := &http.Transport{
		TLSClientConfig:     tlsConf,
		Proxy:               nil, // straight to the scanner: no proxy sees the pages
		ForceAttemptHTTP2:   false,
		MaxIdleConns:        4,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	return &Client{
		base: u,
		key:  cfg.Key,
		http: &http.Client{
			Transport: tr,
			Timeout:   callTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse // the service never redirects
			},
		},
	}, nil
}

// GoodName reports whether name passes the reader's own name rules
// (service.py good_name).
func GoodName(name string) bool {
	if !utf8.ValidString(name) {
		return false
	}
	n := utf8.RuneCountInString(name)
	if n < 1 || n > MaxName {
		return false
	}
	for _, r := range name {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 || r == 127 {
			return false
		}
	}
	if name[0] == '.' || name[0] == '~' {
		return false
	}
	if last := name[len(name)-1]; last == '.' || last == ' ' {
		return false
	}
	return !strings.HasSuffix(strings.ToLower(name), ".part")
}

// SHA256 is body's SHA-256 as the reader names pages: 64 lower-case hex.
func SHA256(body []byte) string {
	s := sha256.Sum256(body)
	return hex.EncodeToString(s[:])
}

func (c *Client) do(ctx context.Context, method, rel, query string, body []byte, limit int64) (int, string, []byte, error) {
	u := *c.base
	u.Path = c.base.Path + rel
	u.RawQuery = query
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return 0, "", nil, fail(BadAnswer)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if CodeOf(err) == BadCert {
			return 0, "", nil, fail(BadCert)
		}
		return 0, "", nil, fail(Unreachable)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, "", nil, fail(Unreachable)
	}
	if int64(len(data)) > limit {
		return 0, "", nil, fail(BadAnswer)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), data, nil
}

func errorFor(status int) error {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError,
		http.StatusLengthRequired:
		return fail(Refused)
	case http.StatusRequestEntityTooLarge:
		return fail(TooLarge)
	case http.StatusNotFound:
		return fail(NotKnown)
	}
	return fail(BadAnswer)
}

// Post sends one page under name. The reader checks the bytes against
// their SHA-256, which this client computes.
func (c *Client) Post(ctx context.Context, name string, body []byte) (State, error) {
	if len(body) == 0 || !GoodName(name) {
		return 0, fail(Refused)
	}
	if len(body) > MaxPage {
		return 0, fail(TooLarge)
	}
	q := url.Values{"sha256": {SHA256(body)}, "name": {name}}
	status, _, _, err := c.do(ctx, http.MethodPost, "pages", q.Encode(), body, 4096)
	if err != nil {
		return 0, err
	}
	switch status {
	case http.StatusAccepted:
		return Queued, nil
	case http.StatusOK:
		return AlreadyRead, nil
	}
	return 0, errorFor(status)
}

// Text asks for a page's text. ready is false while the reader is still
// waiting or reading (202).
func (c *Client) Text(ctx context.Context, sha string) (text string, ready bool, err error) {
	if !hex64.MatchString(sha) {
		return "", false, fail(Refused)
	}
	status, ctype, data, err := c.do(ctx, http.MethodGet, "text/"+sha, "", nil, maxText)
	if err != nil {
		return "", false, err
	}
	switch status {
	case http.StatusAccepted:
		return "", false, nil
	case http.StatusOK:
		if !strings.HasPrefix(ctype, "text/plain") || !utf8.Valid(data) {
			return "", false, fail(BadAnswer)
		}
		return string(data), true, nil
	}
	return "", false, errorFor(status)
}

// Forget tells the reader to drop the page and all it made from it. A page
// the reader no longer knows is already forgotten: 404 is success.
func (c *Client) Forget(ctx context.Context, sha string) error {
	if !hex64.MatchString(sha) {
		return fail(Refused)
	}
	status, _, _, err := c.do(ctx, http.MethodDelete, "bundles/"+sha, "", nil, 4096)
	if err != nil {
		return err
	}
	if status == http.StatusNoContent || status == http.StatusNotFound {
		return nil
	}
	return errorFor(status)
}

// Hold reports whether the reader is paused (pages taken but not read).
func (c *Client) Hold(ctx context.Context) (bool, error) {
	status, _, data, err := c.do(ctx, http.MethodGet, "hold", "", nil, 4096)
	if err != nil {
		return false, err
	}
	if status != http.StatusOK {
		return false, errorFor(status)
	}
	switch string(bytes.TrimSpace(data)) {
	case `{"hold": true}`, `{"hold":true}`:
		return true, nil
	case `{"hold": false}`, `{"hold":false}`:
		return false, nil
	}
	return false, fail(BadAnswer)
}
