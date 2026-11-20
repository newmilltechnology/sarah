package stedi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

// maxBody bounds a response body read into memory.
const maxBody = 32 << 20

// request is one HTTP call the adapter makes.
type request struct {
	method      string
	url         string
	body        []byte // nil for a GET
	idempotency string // the Idempotency-Key header, or empty
}

// response is a 2xx answer: its body and the trace id, when it had one.
type response struct {
	status int
	body   []byte
}

// send makes r with the tenant's key, trying again with the same headers
// (and so the same Idempotency-Key) on 429, 5xx or a transport failure, up to
// MaxAttempts tries, never on another 4xx. A non-2xx answer becomes an
// *Error; its body is read only for Stedi's trace id and is never kept.
func (p *Provider) send(ctx context.Context, tenantID string, r request) (response, error) {
	key, err := p.cfg.Keys(ctx, tenantID)
	if err != nil || key == "" {
		return response{}, errc(CodeKeyUnavailable)
	}
	var last error
	for n := 1; ; n++ {
		var body io.Reader
		if r.body != nil {
			body = bytes.NewReader(r.body)
		}
		req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
		if err != nil {
			return response{}, errc(CodeConfig)
		}
		req.Header.Set("Authorization", key)
		req.Header.Set("Accept", "application/json")
		if r.body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if r.idempotency != "" {
			req.Header.Set("Idempotency-Key", r.idempotency)
		}
		resp, err := p.cfg.Client.Do(req)
		var wait time.Duration
		if err != nil {
			// The transport error can name the URL; it is not kept.
			if ctx.Err() != nil {
				return response{}, errc(CodeTransport)
			}
			last = errc(CodeTransport)
		} else {
			data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
			resp.Body.Close()
			switch {
			case resp.StatusCode >= 200 && resp.StatusCode < 300:
				if rerr != nil || len(data) > maxBody {
					return response{}, &Error{Code: CodeBadResponse, Status: resp.StatusCode}
				}
				return response{status: resp.StatusCode, body: data}, nil
			case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
				code := CodeUnavailable
				if resp.StatusCode == http.StatusTooManyRequests {
					code = CodeRateLimited
				}
				last = &Error{Code: code, Status: resp.StatusCode, TraceID: traceID(data)}
				wait = retryAfter(resp.Header.Get("Retry-After"))
			default:
				return response{}, &Error{Code: codeFor(resp.StatusCode), Status: resp.StatusCode, TraceID: traceID(data)}
			}
		}
		if n >= p.cfg.MaxAttempts {
			return response{}, last
		}
		if b := p.cfg.Backoff(n); b > wait {
			wait = b
		}
		if err := p.cfg.Sleep(ctx, wait); err != nil {
			return response{}, last
		}
	}
}

// codeFor maps a 4xx other than 429.
func codeFor(status int) Code {
	switch status {
	case http.StatusUnauthorized:
		return CodeUnauthorized
	case http.StatusForbidden:
		return CodeForbidden
	case http.StatusNotFound:
		return CodeNotFound
	default:
		return CodeRejected
	}
}

// retryAfter reads a Retry-After of whole seconds, capped at 60; anything
// else is zero.
func retryAfter(v string) time.Duration {
	s, err := strconv.Atoi(v)
	if err != nil || s <= 0 {
		return 0
	}
	if s > 60 {
		s = 60
	}
	return time.Duration(s) * time.Second
}

// traceID reads meta.traceId from a JSON body, and nothing else. An id that
// is not a short token is dropped.
func traceID(body []byte) string {
	var v struct {
		Meta struct {
			TraceID string `json:"traceId"`
		} `json:"meta"`
	}
	if json.Unmarshal(body, &v) != nil || !token(v.Meta.TraceID, 128) {
		return ""
	}
	return v.Meta.TraceID
}

// token reports whether s is 1 to max letters, digits, hyphens, underscores
// or dots.
func token(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}
