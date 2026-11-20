// Package sbsvc issues superbills: the itemized statement of services and
// payments a self-pay client sends to their insurer for out-of-network
// reimbursement. A superbill is written once, with the page the client was
// given, and never changed (migration 5005 grants no UPDATE).
package sbsvc

import (
	"context"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

// ErrNotFound means the superbill does not exist or must not be revealed.
var ErrNotFound = estapi.ErrNotFound

// Store keeps issued superbills. Every method is scoped to one clinic.
type Store interface {
	// Save writes s with its lines, page and audit events, in one
	// transaction.
	Save(ctx context.Context, s estimates.Superbill, page []byte, events []audit.Event) error
	// Get returns one superbill with its lines, or ErrNotFound.
	Get(ctx context.Context, tenantID, id string) (estimates.Superbill, error)
	// ListForClient returns a client's superbills, newest first.
	ListForClient(ctx context.Context, tenantID, clientRef string) ([]estimates.Superbill, error)
	// Page returns the page a superbill was issued with, or ErrNotFound.
	Page(ctx context.Context, tenantID, id string) ([]byte, error)
}
