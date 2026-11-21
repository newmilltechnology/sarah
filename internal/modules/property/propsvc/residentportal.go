package propsvc

import (
	"context"
	"errors"
	"strings"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
)

// The resident portal. A resident signs in through the core's resident
// layer with a code to their email or phone; they are never a staff actor,
// so these calls take who they are and decide everything here: only their
// own active leases, their ledger and their own repair requests. Every read
// and change is audited with the resident's id, source "portal".

// Audit actions of the resident portal.
const (
	ActionPortalRead    = "property.portal_read"
	ActionPortalRequest = "property.portal_request"
)

// portalSource is the audit source of a resident's own actions.
const portalSource = "portal"

// ResidentRef is a signed-in resident.
type ResidentRef struct{ TenantID, ResidentID string }

// ResidentLease is one of the resident's active leases as they see it.
type ResidentLease struct {
	Lease        property.Lease
	UnitLabel    string
	PropertyName string
	Street       string
	City         string
	Balance      payments.Money
	Charges      []property.Charge // newest first, at most RecentCharges
	Payments     []property.Payment
}

// RecentCharges is how many charges the resident's home shows.
const RecentCharges = 12

// ResidentHome is the resident's first page.
type ResidentHome struct {
	FirstName  string
	Leases     []ResidentLease
	AfterHours string // the business's after-hours emergency number, if set
}

func (s *Service) recordResident(ctx context.Context, ref ResidentRef, action, objType, objID, outcome string) error {
	if err := s.writer.Record(ctx, audit.Event{TenantID: ref.TenantID, Action: action, ObjectType: objType, ObjectID: objID,
		Outcome: outcome, Source: portalSource}); err != nil {
		return ErrInternal
	}
	return nil
}

// FindResident is the sign-in lookup: the one current resident of the
// business whose email (channel "email", lower case) or phone (channel
// "sms", digits with an optional leading +) matches. A match shared by two
// current residents finds no one, so a code never goes to the wrong person.
func (s *Service) FindResident(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	if !ids.IsUUID(tenantID) || address == "" {
		return "", false, nil
	}
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return "", false, ErrInternal
	}
	if !cfg.Enabled {
		return "", false, nil
	}
	residents, err := s.store.ListResidents(ctx, tenantID)
	if err != nil {
		return "", false, ErrInternal
	}
	var found []string
	for _, r := range residents {
		if r.Archived { // an erased resident is always archived
			continue
		}
		if channel == "email" && r.Email != "" && strings.EqualFold(r.Email, address) ||
			channel == "sms" && r.Phone != "" && phoneMatches(r.Phone, address) {
			found = append(found, r.ID)
		}
	}
	var active []string
	for _, id := range found {
		ok, err := s.ResidentActive(ctx, tenantID, id)
		if err != nil {
			return "", false, err
		}
		if ok {
			active = append(active, id)
		}
	}
	if len(active) != 1 {
		return "", false, nil
	}
	return active[0], true, nil
}

// phoneMatches compares a stored E.164 number with a typed one: with its
// +, without it, or as ten US digits.
func phoneMatches(stored, typed string) bool {
	switch {
	case strings.HasPrefix(typed, "+"):
		return stored == typed
	case stored == "+"+typed:
		return true
	default:
		return len(typed) == 10 && stored == "+1"+typed
	}
}

// ResidentActive reports whether a resident may use the portal: named (not
// archived or erased) and on at least one active lease, with the module on.
// A resident who moves out loses access when their lease ends.
func (s *Service) ResidentActive(ctx context.Context, tenantID, residentID string) (bool, error) {
	_, leases, err := s.residentLeases(ctx, ResidentRef{TenantID: tenantID, ResidentID: residentID})
	if err != nil {
		return false, err
	}
	return len(leases) > 0, nil
}

// residentLeases loads a current resident and their active leases; a
// resident who may not use the portal gets none.
func (s *Service) residentLeases(ctx context.Context, ref ResidentRef) (property.Resident, []property.Lease, error) {
	if !ids.IsUUID(ref.TenantID) || !ids.IsUUID(ref.ResidentID) {
		return property.Resident{}, nil, nil
	}
	cfg, err := s.config.Config(ctx, ref.TenantID)
	if err != nil {
		return property.Resident{}, nil, ErrInternal
	}
	if !cfg.Enabled {
		return property.Resident{}, nil, nil
	}
	r, err := s.store.GetResident(ctx, ref.TenantID, ref.ResidentID)
	if errors.Is(err, ErrNotFound) {
		return property.Resident{}, nil, nil
	}
	if err != nil {
		return property.Resident{}, nil, ErrInternal
	}
	if r.Archived { // an erased resident is always archived
		return property.Resident{}, nil, nil
	}
	all, err := s.store.ActiveLeases(ctx, ref.TenantID)
	if err != nil {
		return property.Resident{}, nil, ErrInternal
	}
	var mine []property.Lease
	for _, l := range all {
		for _, id := range l.ResidentIDs {
			if id == ref.ResidentID {
				mine = append(mine, l)
				break
			}
		}
	}
	return r, mine, nil
}

// portalAllow loads the resident for one portal call, refusing anyone who
// may not use the portal; every refusal is audited.
func (s *Service) portalAllow(ctx context.Context, ref ResidentRef, action string) (property.Resident, []property.Lease, error) {
	r, leases, err := s.residentLeases(ctx, ref)
	if err != nil {
		return r, nil, err
	}
	if len(leases) == 0 {
		if ids.IsUUID(ref.TenantID) && ids.IsUUID(ref.ResidentID) {
			_ = s.recordResident(ctx, ref, action, ObjectResident, ref.ResidentID, OutcomeDenied)
		}
		return r, nil, ErrForbidden
	}
	return r, leases, nil
}

// ResidentHomePage returns the resident's active leases with their unit,
// balance and recent charges and payments. The read is audited.
func (s *Service) ResidentHomePage(ctx context.Context, ref ResidentRef) (ResidentHome, error) {
	r, leases, err := s.portalAllow(ctx, ref, ActionPortalRead)
	if err != nil {
		return ResidentHome{}, err
	}
	out := ResidentHome{FirstName: r.FirstName}
	if cfg, err := s.config.Config(ctx, ref.TenantID); err == nil {
		out.AfterHours = cfg.AfterHoursPhone
	}
	for _, l := range leases {
		u, err := s.store.GetUnit(ctx, ref.TenantID, l.UnitID)
		if err != nil {
			return ResidentHome{}, ErrInternal
		}
		p, err := s.store.GetProperty(ctx, ref.TenantID, u.PropertyID)
		if err != nil {
			return ResidentHome{}, ErrInternal
		}
		cs, ps, err := s.store.Ledger(ctx, ref.TenantID, l.ID)
		if err != nil {
			return ResidentHome{}, ErrInternal
		}
		bal, err := property.Balance(cs, ps)
		if err != nil {
			return ResidentHome{}, ErrInternal
		}
		rl := ResidentLease{Lease: l, UnitLabel: u.Label, PropertyName: p.Name, Street: p.Street, City: p.City, Balance: bal}
		for i := len(cs) - 1; i >= 0 && len(rl.Charges) < RecentCharges; i-- {
			if !cs[i].Voided {
				rl.Charges = append(rl.Charges, cs[i])
			}
		}
		for i := len(ps) - 1; i >= 0 && len(rl.Payments) < RecentCharges; i-- {
			rl.Payments = append(rl.Payments, ps[i])
		}
		out.Leases = append(out.Leases, rl)
	}
	return out, s.recordResident(ctx, ref, ActionPortalRead, ObjectResident, ref.ResidentID, OutcomeAllowed)
}

// ResidentRequests returns the requests the resident opened or that name
// them, newest first. The read is audited.
func (s *Service) ResidentRequests(ctx context.Context, ref ResidentRef) ([]property.Request, error) {
	if _, _, err := s.portalAllow(ctx, ref, ActionPortalRead); err != nil {
		return nil, err
	}
	all, err := s.store.ListRequests(ctx, ref.TenantID, false)
	if err != nil {
		return nil, ErrInternal
	}
	out := []property.Request{}
	for _, q := range all {
		if q.ResidentID == ref.ResidentID {
			out = append(out, q)
		}
	}
	return out, s.recordResident(ctx, ref, ActionPortalRead, ObjectRequest, "", OutcomeAllowed)
}

// PortalRequestInput is what a resident sends to ask for a repair.
type PortalRequestInput struct {
	UnitID    string // one of the units of their active leases
	Category  property.Category
	Summary   string
	Details   string
	Emergency bool
}

// ResidentOpenRequest opens a repair request on one of the resident's own
// units. It waits for the administrator's approval, unless it is an
// emergency, which starts open and urgent.
func (s *Service) ResidentOpenRequest(ctx context.Context, ref ResidentRef, in PortalRequestInput) (property.Request, error) {
	_, leases, err := s.portalAllow(ctx, ref, ActionPortalRequest)
	if err != nil {
		return property.Request{}, err
	}
	mine := false
	for _, l := range leases {
		mine = mine || l.UnitID == in.UnitID
	}
	id, err := newID()
	if err != nil {
		return property.Request{}, err
	}
	now := s.now()
	q := property.Request{ID: id, TenantID: ref.TenantID, UnitID: in.UnitID, ResidentID: ref.ResidentID, Category: in.Category,
		Priority: property.Normal, Summary: in.Summary, Details: in.Details, Status: property.Pending, Emergency: in.Emergency,
		Synthetic: true, CreatedAt: now, UpdatedAt: now}
	if in.Emergency {
		q.Status, q.Priority = property.Open, property.Urgent
	}
	if !mine || q.Validate() != nil {
		_ = s.recordResident(ctx, ref, ActionPortalRequest, ObjectRequest, id, OutcomeDenied)
		return property.Request{}, ErrInvalid
	}
	if err := s.recordResident(ctx, ref, ActionPortalRequest, ObjectRequest, id, OutcomeAllowed); err != nil {
		return property.Request{}, err
	}
	if err := s.store.InsertRequest(ctx, q, ""); err != nil {
		_ = s.recordResident(ctx, ref, ActionPortalRequest, ObjectRequest, id, OutcomeError)
		return property.Request{}, ErrInternal
	}
	return q, nil
}
