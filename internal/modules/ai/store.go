package ai

import (
	"context"
	"errors"
	"time"
)

// RequestRow is one suggestion request as a Store keeps it: ids, codes,
// hashes and counts, never content.
type RequestRow struct {
	ID, TenantID, ActionID, ActorID string
	SubjectType, SubjectID          string
	Status, Code                    string
	Backend, ModelID, ModelSHA256   string
	InputSHA256, OutputSHA256       string
	TokensIn, TokensOut             int
	CreatedAt                       time.Time
	StartedAt, FinishedAt           *time.Time
	DecidedAt                       *time.Time
	Decision                        string
	Synthetic                       bool
}

// String shows ids and the status only.
func (r RequestRow) String() string {
	return "ai.RequestRow{ID:" + r.ID + " Status:" + r.Status + "}"
}

// GoString shows ids and the status only.
func (r RequestRow) GoString() string { return r.String() }

// OutputRow is a suggestion's sealed output. OutputEnc is empty once the
// purge has blanked it.
type OutputRow struct {
	TenantID, RequestID string
	OutputEnc           []byte
	ExpiresAt           time.Time
}

// String shows ids only.
func (o OutputRow) String() string { return "ai.OutputRow{RequestID:" + o.RequestID + "}" }

// GoString shows ids only.
func (o OutputRow) GoString() string { return o.String() }

// Finish is what the worker writes when a request ends: Status is ready
// or failed; for ready, Output is the sealed output.
type Finish struct {
	Status, Code                  string
	Backend, ModelID, ModelSHA256 string
	OutputSHA256                  string
	TokensIn, TokensOut           int
	At                            time.Time
	Output                        *OutputRow
}

// Store keeps the requests and outputs per tenant. Every call is scoped to
// tenantID. Implementations must be safe for concurrent use.
type Store interface {
	// Insert files a new request (status queued).
	Insert(ctx context.Context, r RequestRow) error
	// Get returns one request; ErrStoreNotFound when there is none.
	Get(ctx context.Context, tenantID, id string) (RequestRow, error)
	// CountSince counts the requests made at or after since, by actorID, or
	// by everyone when actorID is "".
	CountSince(ctx context.Context, tenantID, actorID string, since time.Time) (int, error)
	// CountPending counts the requests queued or running.
	CountPending(ctx context.Context, tenantID string) (int, error)
	// Start moves a queued request to running; ErrStoreConflict when it is
	// not queued.
	Start(ctx context.Context, tenantID, id string, at time.Time) error
	// Finish ends a running request as f says, and files its output when
	// ready; ErrStoreConflict when it is not running.
	Finish(ctx context.Context, tenantID, id string, f Finish) error
	// Output returns a request's output; ErrStoreNotFound when there is none.
	Output(ctx context.Context, tenantID, id string) (OutputRow, error)
	// Decide records the person's decision on a ready request;
	// ErrStoreConflict when it is not ready.
	Decide(ctx context.Context, tenantID, id, decision string, at time.Time) error
	// Purge marks ready requests whose output expired at or before now as
	// expired, fails requests still queued or running that were created
	// before stale (code timeout), and blanks every output that expired or
	// whose request was decided. It returns how many outputs it blanked.
	Purge(ctx context.Context, tenantID string, now, stale time.Time) (int, error)
}

var (
	// ErrStoreNotFound is a Store's not found.
	ErrStoreNotFound = errors.New("ai: not found in store")
	// ErrStoreConflict is a Store's refusal of a change the row's state
	// does not allow.
	ErrStoreConflict = errors.New("ai: store conflict")
)

// OutputAAD binds a sealed output to its tenant and suggestion.
func OutputAAD(tenantID, suggestionID string) []byte {
	return []byte("ai.output:" + tenantID + ":" + suggestionID)
}
