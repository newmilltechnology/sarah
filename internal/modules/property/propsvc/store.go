// Package propsvc is the property module's service: properties and units,
// residents, leases, the rent ledger, maintenance requests and documents,
// each behind the core's decision (internal/guard) and audited by id only,
// plus the system job that posts monthly rent and late fees.
package propsvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
)

// Errors a Store returns.
var (
	ErrNotFound       = errors.New("propsvc: not found")
	ErrDuplicate      = errors.New("propsvc: duplicate")
	ErrConflict       = errors.New("propsvc: conflicts with the current state")
	ErrAlreadyVoided  = errors.New("propsvc: charge already voided")
	ErrNotPending     = errors.New("propsvc: payment is not pending")
	ErrRefundTooLarge = errors.New("propsvc: refund larger than what is left")
	ErrNotRefundable  = errors.New("propsvc: payment cannot be refunded")
)

// Store keeps the module's records. Every call names its tenant, and an
// implementation never returns or changes another tenant's rows. by is the
// acting user's id, empty for a system job. Nothing is ever deleted.
type Store interface {
	InsertProperty(ctx context.Context, p property.Property, by string) error
	// UpdateProperty saves name, address, kind and archived.
	UpdateProperty(ctx context.Context, p property.Property) error
	GetProperty(ctx context.Context, tenantID, id string) (property.Property, error)
	ListProperties(ctx context.Context, tenantID string) ([]property.Property, error)

	// InsertUnit is ErrDuplicate for a label already used in the property.
	InsertUnit(ctx context.Context, u property.Unit, by string) error
	// UpdateUnit saves label, rooms, size, market rent and status.
	UpdateUnit(ctx context.Context, u property.Unit) error
	GetUnit(ctx context.Context, tenantID, id string) (property.Unit, error)
	ListUnits(ctx context.Context, tenantID, propertyID string) ([]property.Unit, error)

	InsertResident(ctx context.Context, r property.Resident, by string) error
	// UpdateResident saves names, addresses, consents and archived.
	UpdateResident(ctx context.Context, r property.Resident) error
	GetResident(ctx context.Context, tenantID, id string) (property.Resident, error)
	ListResidents(ctx context.Context, tenantID string) ([]property.Resident, error)

	// InsertLease saves a draft lease and its residents.
	InsertLease(ctx context.Context, l property.Lease, by string) error
	GetLease(ctx context.Context, tenantID, id string) (property.Lease, error)
	// ListLeases returns a unit's leases, or every lease when unitID is
	// empty, newest first.
	ListLeases(ctx context.Context, tenantID, unitID string) ([]property.Lease, error)
	// ActiveLeases returns every active lease.
	ActiveLeases(ctx context.Context, tenantID string) ([]property.Lease, error)
	// ActivateLease moves a draft lease to active and its unit to occupied,
	// at once. ErrNotFound; ErrConflict when the lease is not a draft or
	// the unit already has an active lease.
	ActivateLease(ctx context.Context, tenantID, leaseID string) error
	// EndLease moves a draft or active lease to ended on the date given
	// and, when it was active, its unit to vacant, at once. ErrNotFound;
	// ErrConflict when it already ended.
	EndLease(ctx context.Context, tenantID, leaseID string, on time.Time) error

	// InsertCharge is ErrDuplicate for a second non-voided rent or late fee
	// of the same period on the same lease.
	InsertCharge(ctx context.Context, c property.Charge, by string) error
	GetCharge(ctx context.Context, tenantID, id string) (property.Charge, error)
	VoidCharge(ctx context.Context, tenantID, id, by string, at time.Time) error
	// InsertPayment is ErrDuplicate for a reused idempotency key.
	InsertPayment(ctx context.Context, p property.Payment, processorName, by string) error
	FinishPayment(ctx context.Context, tenantID, id string, status payments.PaymentStatus, processorRef, declineCode string, at time.Time) (property.Payment, error)
	GetPayment(ctx context.Context, tenantID, id string) (property.Payment, error)
	AddRefund(ctx context.Context, r Refund) (property.Payment, error)
	// Ledger returns a lease's charges and payments, oldest first.
	Ledger(ctx context.Context, tenantID, leaseID string) ([]property.Charge, []property.Payment, error)

	// InsertDepositItem is ErrConflict once the lease's deposit is settled.
	InsertDepositItem(ctx context.Context, d property.DepositItem, by string) error
	GetDepositItem(ctx context.Context, tenantID, id string) (property.DepositItem, error)
	// VoidDepositItem is ErrAlreadyVoided for a voided item and ErrConflict
	// once the deposit is settled.
	VoidDepositItem(ctx context.Context, tenantID, id string) error
	// DepositItems returns a lease's items, oldest first, voided ones too.
	DepositItems(ctx context.Context, tenantID, leaseID string) ([]property.DepositItem, error)
	// DepositSettlement returns a lease's settlement; ok is false when
	// there is none.
	DepositSettlement(ctx context.Context, tenantID, leaseID string) (property.DepositSettlement, bool, error)
	// SettleDeposit saves the settlement and its adjustment (nil when the
	// deposit and deductions cancel out) at once. It is ErrConflict when the
	// lease has not ended, is already settled, or the items or deposit
	// changed from what the settlement holds.
	SettleDeposit(ctx context.Context, st property.DepositSettlement, adj *property.Charge, by string) error

	InsertRequest(ctx context.Context, r property.Request, by string) error
	GetRequest(ctx context.Context, tenantID, id string) (property.Request, error)
	// UpdateRequest saves status, priority, scheduled_for, closed_at,
	// details, the assignee, decline_reason and updated_at, only while the
	// stored status is still from. ErrConflict when it has moved on;
	// ErrNotFound for an assignee that is not one of the tenant's.
	UpdateRequest(ctx context.Context, r property.Request, from property.RequestStatus) error
	// ListRequests returns requests newest first; open only when openOnly.
	ListRequests(ctx context.Context, tenantID string, openOnly bool) ([]property.Request, error)

	InsertVendor(ctx context.Context, v property.Vendor, by string) error
	// UpdateVendor saves name, trade, contact details and archived.
	UpdateVendor(ctx context.Context, v property.Vendor) error
	GetVendor(ctx context.Context, tenantID, id string) (property.Vendor, error)
	// ListVendors returns the tenant's vendors by name.
	ListVendors(ctx context.Context, tenantID string) ([]property.Vendor, error)
	// StaffAssignable reports whether userID is an enabled user of the
	// tenant who may be assigned repairs: a maintenance tech or an admin.
	StaffAssignable(ctx context.Context, tenantID, userID string) (bool, error)

	// AddVendorMember links a vendor-role user to a vendor. ErrNotFound when
	// the user is not an enabled vendor-role user of the tenant or the
	// vendor is unknown; ErrDuplicate when the user already works for one.
	AddVendorMember(ctx context.Context, tenantID, vendorID, userID, by string) error
	// RemoveVendorMember ends a user's current link; ErrNotFound when none.
	RemoveVendorMember(ctx context.Context, tenantID, userID string) error
	// VendorOf returns the vendor a user currently works for; ErrNotFound
	// when none.
	VendorOf(ctx context.Context, tenantID, userID string) (string, error)
	// ListVendorMembers returns the ids of the users working for a vendor.
	ListVendorMembers(ctx context.Context, tenantID, vendorID string) ([]string, error)
	// ListAssigned returns the approved, unfinished requests assigned to
	// who.VendorID when set, else to who.UserID, oldest first.
	ListAssigned(ctx context.Context, tenantID string, who Assignee) ([]property.Request, error)

	// InsertMedia saves a new, unattached media row; ErrNotFound when the
	// request is not the tenant's.
	InsertMedia(ctx context.Context, m property.Media) error
	GetMedia(ctx context.Context, tenantID, id string) (property.Media, error)
	// AttachMedia records a complete file on an unattached row; ErrConflict
	// when the row is already attached.
	AttachMedia(ctx context.Context, m property.Media) error
	// ListMedia returns a request's media, oldest first.
	ListMedia(ctx context.Context, tenantID, requestID string) ([]property.Media, error)

	// InsertDocument saves a document and its bytes; the store seals the
	// bytes before they reach the database. A document sent over the upload
	// path (ByUpload) is saved pending, with no bytes.
	InsertDocument(ctx context.Context, d property.Document, content []byte, by string) error
	// AttachDocument records a pending document's finished upload; a
	// document not pending is ErrConflict.
	AttachDocument(ctx context.Context, tenantID, id, uploadID string) error
	// GetDocument returns a document and, unless it came by upload or was
	// erased, its bytes.
	GetDocument(ctx context.Context, tenantID, id string) (property.Document, []byte, error)
	ListDocuments(ctx context.Context, tenantID string, owner property.OwnerType, ownerID string) ([]property.Document, error)

	// EraseResident saves one resident's erasure at once: the resident
	// overwritten with the tombstone, the documents' bytes dropped and
	// titles and hashes overwritten, the media rows marked erased, and the
	// requests' details blanked. ErrNotFound for an unknown resident;
	// ErrConflict when already erased.
	EraseResident(ctx context.Context, tenantID string, e Erasure) error
}

// Refund is one refund as the store records it.
type Refund struct {
	ID             string
	TenantID       string
	PaymentID      string
	Amount         payments.Money
	RefundRef      string
	IdempotencyKey string
	By             string
	At             time.Time
}
