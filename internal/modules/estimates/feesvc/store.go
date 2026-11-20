// Package feesvc holds the clinic's fee schedule, its billing identity, each
// clinician's billing details and the per-client self-pay flag, behind a
// Service that checks permission and audits every read and write.
//
// The Service implements estapi.FeeSchedule, the read API the payments and
// claims modules use. A change and its audit record are saved together, the
// way the care team saves its changes (Nicky, 2026-11-19: no change without
// its record); refusals and views are written straight to the chain.
package feesvc

import (
	"context"
	"errors"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

var (
	// ErrNotFound means the entry does not exist or must not be revealed.
	// It is estapi.ErrNotFound, whose text is the not-found code only.
	ErrNotFound = estapi.ErrNotFound
	// ErrDuplicateActive means another active fee entry already has this
	// service code or appointment type.
	ErrDuplicateActive = errors.New("feesvc: another active fee entry has this service code or appointment type")
)

// Store holds the records. Every method is scoped to one clinic. Nothing is
// ever deleted: a fee entry is retired by saving it with Active false. Each
// write saves its audit event with the change, all or nothing.
type Store interface {
	// ListFees returns every fee entry of the clinic, retired ones too,
	// ordered by code then id.
	ListFees(ctx context.Context, tenantID string) ([]estimates.FeeEntry, error)
	// GetFeeByCode returns the active entry for code, or ErrNotFound.
	GetFeeByCode(ctx context.Context, tenantID, code string) (estimates.FeeEntry, error)
	// GetFeeByAppointmentType returns the active entry mapped to typeID, and
	// false when there is none.
	GetFeeByAppointmentType(ctx context.Context, tenantID, typeID string) (estimates.FeeEntry, bool, error)
	// InsertFee saves a new entry with the id it carries.
	InsertFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error
	// UpdateFee replaces the entry with f.ID, or returns ErrNotFound.
	UpdateFee(ctx context.Context, f estimates.FeeEntry, e audit.Event) error

	// GetIdentity returns the clinic's billing identity, and false when it
	// is not set.
	GetIdentity(ctx context.Context, tenantID string) (estimates.BillingIdentity, bool, error)
	// PutIdentity sets the clinic's billing identity.
	PutIdentity(ctx context.Context, b estimates.BillingIdentity, e audit.Event) error

	// GetClinician returns a clinician's billing details, and false when
	// they are not set.
	GetClinician(ctx context.Context, tenantID, userID string) (estimates.ClinicianBilling, bool, error)
	// PutClinician sets a clinician's billing details.
	PutClinician(ctx context.Context, c estimates.ClinicianBilling, e audit.Event) error

	// GetSelfPay returns a client's self-pay flag, and whether it is set.
	GetSelfPay(ctx context.Context, tenantID, clientRef string) (selfPay, set bool, err error)
	// PutSelfPay sets a client's self-pay flag.
	PutSelfPay(ctx context.Context, tenantID, clientRef string, selfPay bool, e audit.Event) error
}
