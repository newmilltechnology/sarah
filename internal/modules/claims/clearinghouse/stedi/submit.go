package stedi

import (
	"context"
	"encoding/json"
	"net/http"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/x12"
	"newmill-platform/internal/modules/claims/x837"
)

// submitResponse is the part of Stedi's answer to a raw 837P submission the
// adapter reads: whether errors is non-empty, and meta.traceId. Field names
// are from the brief's reading of the docs (unverified against a live
// answer). Nothing else is decoded: status, claimReference, controlNumber,
// payer and x12 are not needed, and the errors' descriptions and the x12 can
// echo claim content (PHI).
type submitResponse struct {
	Errors []json.RawMessage `json:"errors"`
}

// Submit implements clearinghouse.Provider. It reads the 837's envelope (a
// file it cannot read is refused with the x12 error), refuses an interchange
// whose ISA15 is not "T" (test mode is the only mode) and any group or set
// that is not an 837P of version 005010X222A1, then posts {"x12": ...} with
// the interchange's IdempotencyKey, trying again with the same key on 429,
// 5xx or a transport failure. A 2xx answer with no errors is the acceptance
// (no 999 is polled for API submissions); the returned submission id is the
// idempotency key.
func (p *Provider) Submit(ctx context.Context, tenantID string, batch []byte) (string, error) {
	if !ids.IsUUID(tenantID) {
		return "", clearinghouse.ErrInvalidTenant
	}
	ic, err := x12.Parse(batch)
	if err != nil {
		return "", err
	}
	// p.cfg.Mode is ModeTest: New refuses anything else.
	if ic.ISA.El(15) != "T" {
		return "", errc(CodeNotTestInterchange)
	}
	if len(ic.Groups) == 0 {
		return "", errc(CodeUnsupported)
	}
	for _, g := range ic.Groups {
		if g.FunctionalID() != "HC" || g.Version() != x837.Version || len(g.Sets) == 0 {
			return "", errc(CodeUnsupported)
		}
		for _, s := range g.Sets {
			if s.ID() != "837" || s.ST.El(3) != x837.Version {
				return "", errc(CodeUnsupported)
			}
		}
	}
	key := IdempotencyKey(tenantID, ic.Control())
	body, err := json.Marshal(struct {
		X12 string `json:"x12"`
	}{X12: string(batch)})
	if err != nil {
		return "", errc(CodeConfig)
	}
	resp, err := p.send(ctx, tenantID, request{method: http.MethodPost, url: p.cfg.SubmitURL, body: body, idempotency: key})
	if err != nil {
		return "", err
	}
	var out submitResponse
	if err := json.Unmarshal(resp.body, &out); err != nil {
		return "", &Error{Code: CodeBadResponse, Status: resp.status}
	}
	trace := traceID(resp.body)
	// Unverified: whether a 2xx can carry errors. If it does, the
	// submission is treated as refused.
	if len(out.Errors) > 0 {
		return "", &Error{Code: CodeRejected, Status: resp.status, TraceID: trace}
	}
	return key, nil
}
