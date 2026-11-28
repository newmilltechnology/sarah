package custsvc

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/phiguard"
)

// The audit actions of the system reads in this file.
const (
	auditNoticeAddress   = "customers.notice_address"
	auditVerifyBirthDate = "customers.verify_birth_date"
	auditJobDetails      = "customers.read"
)

// _ asserts what the Service publishes.
var (
	_ custapi.DetailReader    = (*Service)(nil)
	_ custapi.JobDetailReader = (*Service)(nil)
	_ custapi.Contacts        = (*Service)(nil)
	_ custapi.Notices         = (*Service)(nil)
	_ custapi.Directory       = (*Service)(nil)
	_ custapi.Eraser          = (*Service)(nil)
)

// jobRecord writes one system audit event with no actor user: action on
// objectType/customerID with oc, from source. A failed write is the
// internal code.
func (s *Service) jobRecord(ctx context.Context, tenantID, action, objectType, customerID, source string, oc outcome) error {
	if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, Action: action, ObjectType: objectType,
		ObjectID: customerID, Outcome: string(oc), Source: source}); err != nil {
		return &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return nil
}

// jobGet is the shared start of a system read: a nameless job or a
// malformed id is not found with no audit event (there is no chain to
// write); a store failure is audited as error and returns the internal code.
func (s *Service) jobGet(ctx context.Context, job authz.SystemJob, tenantID, customerID, action, objectType string) (customers.Customer, bool, error) {
	if err := job.Check(); err != nil || !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return customers.Customer{}, false, custapi.ErrNotFound
	}
	c, found, err := s.store.Get(ctx, tenantID, customerID)
	if err != nil {
		_ = s.jobRecord(ctx, tenantID, action, objectType, customerID, job.Source(), outcomeError)
		return customers.Customer{}, false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return c, found, nil
}

// NoticeAddress returns, to a system job, the address for a notice of
// purpose to an active customer: the email for ChannelEmail whatever the
// reminder consent, the phone for ChannelSMS only when the customer agreed
// to SMS. A purpose no layer registered (Registry.AddNoticePurpose), an
// unknown, inactive or erased customer, and no address are all
// custapi.ErrNotFound. Every call is audited as customers.notice_address
// with ObjectType the purpose. The address is P1: never log it.
func (s *Service) NoticeAddress(ctx context.Context, job authz.SystemJob, tenantID, customerID string, ch custapi.Channel, purpose string) (string, error) {
	if !s.reg.noticePurpose(purpose) {
		if job.Check() == nil && ids.IsUUID(tenantID) && ids.IsUUID(customerID) {
			if err := s.jobRecord(ctx, tenantID, auditNoticeAddress, auditObjectType, customerID, job.Source(), outcomeDenied); err != nil {
				return "", err
			}
		}
		return "", custapi.ErrNotFound
	}
	c, found, err := s.jobGet(ctx, job, tenantID, customerID, auditNoticeAddress, purpose)
	if err != nil {
		return "", err
	}
	addr := ""
	if found && c.Status == customers.StatusActive && c.ErasedAt == nil {
		switch ch {
		case custapi.ChannelEmail:
			addr = c.Email
		case custapi.ChannelSMS:
			if allows(c.ContactPrefs, custapi.ChannelSMS) {
				addr = c.Phone
			}
		}
	}
	if addr == "" {
		if err := s.jobRecord(ctx, tenantID, auditNoticeAddress, purpose, customerID, job.Source(), outcomeDenied); err != nil {
			return "", err
		}
		return "", custapi.ErrNotFound
	}
	if err := s.jobRecord(ctx, tenantID, auditNoticeAddress, purpose, customerID, job.Source(), outcomeAllowed); err != nil {
		return "", err
	}
	return addr, nil
}

// VerifyBirthDate reports, to a system job (the portal checking a link),
// whether dob is the date of birth on file for customerID, comparing year,
// month and day only. It never returns the date. An unknown or erased
// customer, and one with no date on file, is custapi.ErrNotFound. Every call
// is audited as customers.verify_birth_date.
func (s *Service) VerifyBirthDate(ctx context.Context, job authz.SystemJob, tenantID, customerID string, dob time.Time) (bool, error) {
	c, found, err := s.jobGet(ctx, job, tenantID, customerID, auditVerifyBirthDate, auditObjectType)
	if err != nil {
		return false, err
	}
	if !found || c.ErasedAt != nil || c.DateOfBirth.IsZero() {
		if err := s.jobRecord(ctx, tenantID, auditVerifyBirthDate, auditObjectType, customerID, job.Source(), outcomeNotFound); err != nil {
			return false, err
		}
		return false, custapi.ErrNotFound
	}
	match := !dob.IsZero() && sameDate(dob, c.DateOfBirth)
	oc := outcomeAllowed
	if !match {
		oc = outcomeDenied
	}
	if err := s.jobRecord(ctx, tenantID, auditVerifyBirthDate, auditObjectType, customerID, job.Source(), oc); err != nil {
		return false, err
	}
	return match, nil
}

// sameDate compares the calendar dates of a and b as written, ignoring the
// time of day and the zone.
func sameDate(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// GetDetailsForJob returns the identifying detail of customerID to a system
// job, audited as customers.read with the job's Source. An unknown or
// erased customer is custapi.ErrNotFound. P1 personal data: never log it.
func (s *Service) GetDetailsForJob(ctx context.Context, job authz.SystemJob, tenantID, customerID string) (custapi.Details, error) {
	c, found, err := s.jobGet(ctx, job, tenantID, customerID, auditJobDetails, auditObjectType)
	if err != nil {
		return custapi.Details{}, err
	}
	if !found || c.ErasedAt != nil {
		if err := s.jobRecord(ctx, tenantID, auditJobDetails, auditObjectType, customerID, job.Source(), outcomeNotFound); err != nil {
			return custapi.Details{}, err
		}
		return custapi.Details{}, custapi.ErrNotFound
	}
	if err := s.jobRecord(ctx, tenantID, auditJobDetails, auditObjectType, customerID, job.Source(), outcomeAllowed); err != nil {
		return custapi.Details{}, err
	}
	return details(c), nil
}
