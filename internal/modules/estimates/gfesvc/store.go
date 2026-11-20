// Package gfesvc issues Good Faith Estimates (45 CFR 149.610) and keeps
// them: issue, supersede, list a client's estimates and hand over the exact
// page that was issued.
//
// A draft lives in the window until it is issued; the store writes an
// estimate once, already issued, with the page the client was given. An
// issued estimate is never changed (migration 5004 enforces it): a correction
// is a new estimate that supersedes it, in the same transaction.
package gfesvc

import (
	"context"
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

var (
	// ErrNotFound means the estimate does not exist or must not be
	// revealed. Its text is the not-found code only.
	ErrNotFound = estapi.ErrNotFound
	// ErrNotSupersedable means the estimate named to be superseded is not an
	// issued estimate of the same client.
	ErrNotSupersedable = errors.New("gfesvc: only an issued estimate of the same client can be superseded")
)

// Store keeps issued estimates. Every method is scoped to one clinic.
type Store interface {
	// SaveIssued writes g, already issued, with its lines and page, and the
	// audit events, all in one transaction. When g.SupersedesID is set, that
	// estimate becomes superseded in the same transaction; it must be an
	// issued estimate of the same client, or ErrNotSupersedable.
	SaveIssued(ctx context.Context, g estimates.GFE, page []byte, events []audit.Event) error
	// Get returns one estimate with its lines, or ErrNotFound.
	Get(ctx context.Context, tenantID, id string) (estimates.GFE, error)
	// ListForClient returns a client's estimates with their lines, newest
	// first.
	ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.GFE, error)
	// Page returns the page an estimate was issued with, or ErrNotFound.
	Page(ctx context.Context, tenantID, id string) ([]byte, error)
}
