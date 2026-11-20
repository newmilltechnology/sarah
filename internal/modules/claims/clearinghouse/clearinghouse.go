// Package clearinghouse is the boundary between the Claims module and a
// clearinghouse: send a batch of 837 bytes, then collect the files that come
// back (999 and 277CA acknowledgements, 835 remittances).
//
// The implementation in use is the local in-memory fake in package fakech.
// Package stedi is a Stedi adapter built for design and tested only against
// a local stand-in; it is not offered in the claims.clearinghouse setting or
// wired in serverwire, and connecting it is Nicky's decision, by name.
package clearinghouse

import (
	"context"
	"errors"
)

// Kind is the kind of a returned file.
type Kind string

// The kinds of file a clearinghouse returns.
const (
	Kind999   Kind = "999"
	Kind277CA Kind = "277CA"
	Kind835   Kind = "835"
)

// File is one file a clearinghouse returned, with the submission it answers.
// Data is X12 and holds PHI: never log it.
type File struct {
	SubmissionID string
	Kind         Kind
	Data         []byte
}

// ErrUnknownProvider is returned when a clinic names a provider that is not
// available.
var ErrUnknownProvider = errors.New("clearinghouse: unknown provider")

// ErrInvalidTenant is returned for a tenant id that is not a lower-case uuid.
var ErrInvalidTenant = errors.New("clearinghouse: invalid tenant")

// Provider is a clearinghouse. Every method is scoped to one tenant: a
// tenant never receives another tenant's files. Implementations must be safe
// for concurrent use.
type Provider interface {
	// Submit sends one 837 interchange and returns the clearinghouse's id
	// for the submission. A file whose envelope cannot be read is refused
	// with an error and nothing is queued.
	Submit(ctx context.Context, tenantID string, batch []byte) (submissionID string, err error)
	// Acknowledgements returns the 999 and 277CA files not fetched before,
	// oldest first. Each file is returned once.
	Acknowledgements(ctx context.Context, tenantID string) ([]File, error)
	// Remittances returns the 835 files not fetched before, oldest first.
	// Each file is returned once.
	Remittances(ctx context.Context, tenantID string) ([]File, error)
}
