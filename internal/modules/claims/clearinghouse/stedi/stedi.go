// Package stedi is a clearinghouse.Provider for Stedi, built for design and
// tested only against a local stand-in (httptest). Nicky picked Stedi for
// design only (Work Order 000203 D2, 2026-11-20): no Stedi account or API
// key exists, and nothing here may be sent to Stedi or any other host. The
// package is not offered in the claims.clearinghouse setting and is not wired
// in serverwire; it stays unreachable until Nicky approves going live, by
// name.
//
// Only test mode exists. New refuses production mode with
// CodeProductionRefused, and nothing in the repository turns it on.
//
// Facts this package is built on (R: stedi.com/docs/healthcare, read
// 2026-11-20, as reported in the coordinator's brief; not verified here
// against a live endpoint):
//
//   - Submit a raw 837P: POST
//     https://healthcare.us.stedi.com/2024-04-01/change/medicalnetwork/professionalclaims/v3/raw-x12-submission
//     with the JSON body {"x12": "<full 837P from ISA>"}. Headers:
//     Authorization: <api key> (no prefix on the raw endpoint's reference
//     page), Content-Type: application/json, and an optional
//     Idempotency-Key (1-255 characters; a retry with the same key within
//     24 hours is not processed twice). ST03 must be 005010X222A1. The payer
//     id goes in NM109 of loop 2010BB.
//   - The response carries status, httpStatusCode, claimReference,
//     controlNumber, errors (an array whose items may carry description),
//     meta.traceId, payer, tradingPartnerServiceId and x12. A 400 carries a
//     message.
//   - Responses come back by polling: GET
//     https://core.us.stedi.com/2023-08-01/polling/transactions?startDateTime=...
//     paged with nextPageToken. Items with direction "INBOUND" and
//     x12.transactionSetIdentifier "277" or "835" are the ones to keep. Each
//     item's X12 is fetched by its fileExecutionId through the
//     file-execution-input endpoint (exact path unverified: Config.FileURL).
//   - No polling endpoint for 999s on API submissions was found, so this
//     package returns no 999: a 2xx answer to Submit is taken as the
//     acceptance of the interchange.
//   - Test mode uses a test API key and ISA15 "T" (an interchange without it
//     gets a 400 with a TA1). The test payer id is "STEDI"; test member ids
//     start STEDI_PAID_, STEDI_PARTIALLY_PAID_ or STEDI_DENIED_. A test key on
//     a production transaction gets a 403.
//
// No URL is written into this package: every endpoint comes from Config, and
// New accepts only https URLs, or http on a loopback host for the stand-in.
//
// The adapter never logs. Its errors are *Error values holding a code and an
// HTTP status only: never the API key, never a request or response body
// (which can carry PHI), never an X12 element.
package stedi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/clearinghouse"
)

// ProviderName is this provider's name in the durable inbox.
const ProviderName = "stedi"

// Mode is the Stedi environment the adapter talks to.
type Mode string

// The modes. Only ModeTest is accepted; ModeProduction is named only so New
// can refuse it with its own code.
const (
	ModeTest       Mode = "test"
	ModeProduction Mode = "production"
)

// Code is a coarse category of an adapter error.
type Code string

// The error codes.
const (
	CodeConfig             Code = "config"               // the Config is incomplete or unsafe
	CodeProductionRefused  Code = "production_refused"   // production mode is not available
	CodeNotTestInterchange Code = "not_test_interchange" // ISA15 is not "T" in test mode
	CodeUnsupported        Code = "unsupported"          // not an 837P of version 005010X222A1
	CodeKeyUnavailable     Code = "key_unavailable"      // the key source gave no key
	CodeRejected           Code = "rejected"             // Stedi refused the request (400, other 4xx, or errors in a 2xx)
	CodeUnauthorized       Code = "unauthorized"         // 401
	CodeForbidden          Code = "forbidden"            // 403, such as a test key on a production transaction
	CodeNotFound           Code = "not_found"            // 404: a wrong URL or an unknown file
	CodeRateLimited        Code = "rate_limited"         // 429 after every try
	CodeUnavailable        Code = "unavailable"          // 5xx after every try
	CodeTransport          Code = "transport"            // no HTTP answer after every try
	CodeBadResponse        Code = "bad_response"         // an answer this package cannot read
	CodeInvalidFile        Code = "invalid_file"         // a fetched 277 or 835 the module's parser refuses
)

// Error is an adapter error: a code, the HTTP status when there was one, and
// Stedi's trace id when the answer carried one (an opaque id for support). It
// never holds the key, a body or an X12 element.
type Error struct {
	Code    Code
	Status  int
	TraceID string
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("stedi: %s (HTTP %d)", e.Code, e.Status)
	}
	return "stedi: " + string(e.Code)
}

func errc(c Code) error { return &Error{Code: c} }

// CodeOf returns the Code of err when it is an *Error, and "" otherwise.
func CodeOf(err error) Code {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return ""
}

// KeySource returns the API key for one tenant. It takes the tenant because
// a Stedi account's poll returns every transaction of that account: an
// account, and so a key, must belong to exactly one tenant, or one clinic
// could receive another's files. The key is never stored in clinic settings.
type KeySource func(ctx context.Context, tenantID string) (string, error)

// TestKeySource returns a KeySource for tests and the local stand-in: it
// answers key for every tenant. It is the only key source this package
// ships.
func TestKeySource(key string) KeySource {
	return func(ctx context.Context, tenantID string) (string, error) { return key, nil }
}

// Config configures a Provider.
type Config struct {
	// SubmitURL is the raw 837P submission endpoint.
	SubmitURL string
	// PollURL is the polling transactions endpoint, without query.
	PollURL string
	// FileURL is the file-execution-input endpoint for one file, with the
	// placeholder "{id}" where the path-escaped fileExecutionId goes. The
	// exact path at Stedi is unverified.
	FileURL string
	// Mode must be ModeTest.
	Mode Mode
	// Client sends every request. Its Timeout must be set.
	Client *http.Client
	// Keys gives the API key per tenant.
	Keys KeySource
	// Inbox is the durable inbox (a claimstore.Store meets it).
	Inbox claimstore.Inbox

	// Now is the clock; nil uses time.Now.
	Now func() time.Time
	// FirstPoll is how far back the first poll of a tenant starts; zero
	// means 24 hours.
	FirstPoll time.Duration
	// Overlap is how far before the stored cursor each poll starts again,
	// so an item Stedi records late is not missed; the inbox drops what was
	// already seen. Zero means 10 minutes.
	Overlap time.Duration
	// MaxPages bounds the pages one poll reads; zero means 100.
	MaxPages int
	// MaxAttempts bounds the tries of one request on 429, 5xx or a
	// transport failure; zero means 4.
	MaxAttempts int
	// Backoff is the wait before try n+1 after try n failed; nil doubles
	// from 500ms up to 8s. A Retry-After of whole seconds, up to 60, wins
	// when it is longer.
	Backoff func(n int) time.Duration
	// Sleep waits d or until ctx ends; nil uses a timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Provider is the Stedi clearinghouse.Provider. Use New.
type Provider struct {
	cfg Config
}

var _ clearinghouse.Provider = (*Provider)(nil)

// New checks cfg and returns a Provider. Production mode is refused with
// CodeProductionRefused; anything else missing or unsafe with CodeConfig.
func New(cfg Config) (*Provider, error) {
	switch cfg.Mode {
	case ModeTest:
	case ModeProduction:
		return nil, errc(CodeProductionRefused)
	default:
		return nil, errc(CodeConfig)
	}
	if cfg.Client == nil || cfg.Client.Timeout <= 0 || cfg.Keys == nil || cfg.Inbox == nil {
		return nil, errc(CodeConfig)
	}
	if strings.Count(cfg.FileURL, "{id}") != 1 {
		return nil, errc(CodeConfig)
	}
	for _, u := range []string{cfg.SubmitURL, cfg.PollURL, strings.Replace(cfg.FileURL, "{id}", "x", 1)} {
		if !safeURL(u) {
			return nil, errc(CodeConfig)
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.FirstPoll <= 0 {
		cfg.FirstPoll = 24 * time.Hour
	}
	if cfg.Overlap <= 0 {
		cfg.Overlap = 10 * time.Minute
	}
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = 100
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 4
	}
	if cfg.Backoff == nil {
		cfg.Backoff = func(n int) time.Duration {
			if n > 5 {
				n = 5
			}
			d := 500 * time.Millisecond << (n - 1)
			if d > 8*time.Second {
				d = 8 * time.Second
			}
			return d
		}
	}
	if cfg.Sleep == nil {
		cfg.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	return &Provider{cfg: cfg}, nil
}

// safeURL accepts an absolute https URL, or an http URL on a loopback host
// (the local stand-in), with no user info, query or fragment.
func safeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	default:
		return false
	}
}

// IdempotencyKey is the Idempotency-Key for one interchange of one tenant:
// the same tenant and ISA13 always give the same key, so a retry, or a
// second Submit of the same bytes, is not processed twice by Stedi within
// its 24-hour window. It is also the submission id Submit returns, and it
// holds no tenant id in the clear.
func IdempotencyKey(tenantID, interchangeControl string) string {
	sum := sha256.Sum256([]byte("newmill-claims/stedi/v1\x00" + tenantID + "\x00" + interchangeControl))
	return "nm-" + hex.EncodeToString(sum[:])
}
