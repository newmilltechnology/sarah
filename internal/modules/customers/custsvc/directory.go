package custsvc

import (
	"context"
	"strings"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/phiguard"
)

// The Directory's audit labels: a system read with no actor user.
const (
	directorySource = "customers.directory"
	auditFind       = "customers.find"
	auditActive     = "customers.active"
)

// Find returns the id of the active, not erased customer of tenantID whose
// email (channel "email", either case) or phone (channel "sms") is address,
// and whether one was found. Two or more matches are no match: an address
// must name one customer. It is audited as customers.find from
// customers.directory, with the found id or none, never the address. It
// reads the tenant's list, since the store has no lookup by address.
func (s *Service) Find(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	if !ids.IsUUID(tenantID) {
		return "", false, nil
	}
	address = strings.TrimSpace(address)
	if address == "" || (channel != string(custapi.ChannelEmail) && channel != string(custapi.ChannelSMS)) {
		return "", false, s.jobRecord(ctx, tenantID, auditFind, auditObjectType, "", directorySource, outcomeNotFound)
	}
	ls, ok := s.store.(ListStore)
	if !ok {
		_ = s.jobRecord(ctx, tenantID, auditFind, auditObjectType, "", directorySource, outcomeError)
		return "", false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	list, err := ls.List(ctx, tenantID)
	if err != nil {
		_ = s.jobRecord(ctx, tenantID, auditFind, auditObjectType, "", directorySource, outcomeError)
		return "", false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	found, many := "", false
	for _, c := range list {
		if c.Status != customers.StatusActive || c.ErasedAt != nil {
			continue
		}
		var hit bool
		if channel == string(custapi.ChannelEmail) {
			hit = c.Email != "" && strings.EqualFold(strings.TrimSpace(c.Email), address)
		} else {
			hit = c.Phone != "" && strings.TrimSpace(c.Phone) == address
		}
		if !hit {
			continue
		}
		if found != "" {
			many = true
			break
		}
		found = c.ID
	}
	if found == "" || many {
		return "", false, s.jobRecord(ctx, tenantID, auditFind, auditObjectType, "", directorySource, outcomeNotFound)
	}
	if err := s.jobRecord(ctx, tenantID, auditFind, auditObjectType, found, directorySource, outcomeAllowed); err != nil {
		return "", false, err
	}
	return found, true, nil
}

// Active reports whether customerID is active, not erased, and allowed by
// every Eligibility a layer registered; an Eligibility error is a no. It is
// audited as customers.active from customers.directory.
func (s *Service) Active(ctx context.Context, tenantID, customerID string) (bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return false, nil
	}
	c, found, err := s.store.Get(ctx, tenantID, customerID)
	if err != nil {
		_ = s.jobRecord(ctx, tenantID, auditActive, auditObjectType, customerID, directorySource, outcomeError)
		return false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	ok := found && c.Status == customers.StatusActive && c.ErasedAt == nil
	if ok {
		for _, e := range s.reg.eligibilities() {
			if allowed, err := e(ctx, tenantID, customerID); err != nil || !allowed {
				ok = false
				break
			}
		}
	}
	oc := outcomeAllowed
	if !ok {
		oc = outcomeDenied
	}
	if err := s.jobRecord(ctx, tenantID, auditActive, auditObjectType, customerID, directorySource, oc); err != nil {
		return false, err
	}
	return ok, nil
}

// RecordExists reports whether customerID is a record of tenantID that was
// not erased, for an owner check that has no actor (the documents
// module's). It reveals nothing else and is not audited: the caller's own
// actor check follows it and is.
func (s *Service) RecordExists(ctx context.Context, tenantID, customerID string) (bool, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(customerID) {
		return false, nil
	}
	c, found, err := s.store.Get(ctx, tenantID, customerID)
	if err != nil {
		return false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return found && c.ErasedAt == nil, nil
}
