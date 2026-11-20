// Package fakeproc is a card processor in memory, for development and tests.
// It never talks to the network. Every token and reference it knows or makes
// starts with "SYNTH".
//
// Tokens:
//
//	SYNTH-tok-ok       the charge succeeds
//	SYNTH-tok-decline  the charge fails with decline code "card_declined"
//	SYNTH-tok-error    the first try of a key returns an error (outcome
//	                   unknown); a retry with the same key succeeds
//	anything else      the charge fails with decline code "invalid_token"
package fakeproc

import (
	"context"
	"errors"
	"strconv"
	"sync"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor"
)

// The tokens the fake knows.
const (
	TokenOK      = "SYNTH-tok-ok"
	TokenDecline = "SYNTH-tok-decline"
	TokenError   = "SYNTH-tok-error"
)

// ErrUnavailable is the error a TokenError charge returns on its first try.
var ErrUnavailable = errors.New("fakeproc: processor unavailable")

type charge struct {
	req      processor.ChargeRequest
	result   processor.ChargeResult
	refunded int64
}

type refund struct {
	req    processor.RefundRequest
	result processor.RefundResult
}

// Fake implements processor.Processor in memory. It is safe for concurrent
// use.
type Fake struct {
	mu         sync.Mutex
	n          int
	byKey      map[string]*charge
	byRef      map[string]*charge
	refunds    map[string]*refund
	erroredKey map[string]bool
	requests   []processor.ChargeRequest
}

var _ processor.Processor = (*Fake)(nil)

// New returns an empty Fake.
func New() *Fake {
	return &Fake{
		byKey:      map[string]*charge{},
		byRef:      map[string]*charge{},
		refunds:    map[string]*refund{},
		erroredKey: map[string]bool{},
	}
}

// Name implements processor.Processor.
func (f *Fake) Name() string { return "fake" }

func (f *Fake) next() string {
	f.n++
	return strconv.Itoa(f.n)
}

// Charge implements processor.Processor. The same key always returns the
// first result; a key reused with another amount, token or reference is
// ErrInvalidRequest.
func (f *Fake) Charge(ctx context.Context, req processor.ChargeRequest) (processor.ChargeResult, error) {
	if err := req.Validate(); err != nil {
		return processor.ChargeResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if c, ok := f.byKey[req.IdempotencyKey]; ok {
		if c.req != req {
			return processor.ChargeResult{}, processor.ErrInvalidRequest
		}
		return c.result, nil
	}
	if req.PaymentMethodToken == TokenError && !f.erroredKey[req.IdempotencyKey] {
		f.erroredKey[req.IdempotencyKey] = true
		return processor.ChargeResult{}, ErrUnavailable
	}
	res := processor.ChargeResult{ProcessorRef: "SYNTH-fake-ch-" + f.next()}
	switch req.PaymentMethodToken {
	case TokenOK, TokenError:
		res.Status = payments.Succeeded
	case TokenDecline:
		res.Status, res.DeclineCode = payments.Failed, "card_declined"
	default:
		res.Status, res.DeclineCode = payments.Failed, "invalid_token"
	}
	c := &charge{req: req, result: res}
	f.byKey[req.IdempotencyKey] = c
	f.byRef[res.ProcessorRef] = c
	return res, nil
}

// Refund implements processor.Processor. Refunds of one charge total at most
// its amount, and only succeeded charges can be refunded. The same key
// always returns the first result.
func (f *Fake) Refund(ctx context.Context, req processor.RefundRequest) (processor.RefundResult, error) {
	if err := req.Validate(); err != nil {
		return processor.RefundResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.refunds[req.IdempotencyKey]; ok {
		if r.req != req {
			return processor.RefundResult{}, processor.ErrInvalidRequest
		}
		return r.result, nil
	}
	c, ok := f.byRef[req.ProcessorRef]
	if !ok || c.result.Status != payments.Succeeded {
		return processor.RefundResult{}, processor.ErrUnknownCharge
	}
	if req.Amount.Currency != c.req.Amount.Currency {
		return processor.RefundResult{}, processor.ErrInvalidRequest
	}
	if c.refunded+req.Amount.Cents > c.req.Amount.Cents {
		return processor.RefundResult{}, processor.ErrRefundTooLarge
	}
	c.refunded += req.Amount.Cents
	res := processor.RefundResult{RefundRef: "SYNTH-fake-re-" + f.next()}
	f.refunds[req.IdempotencyKey] = &refund{req: req, result: res}
	return res, nil
}

// Requests returns a copy of every charge request received, in order.
func (f *Fake) Requests() []processor.ChargeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]processor.ChargeRequest, len(f.requests))
	copy(out, f.requests)
	return out
}
