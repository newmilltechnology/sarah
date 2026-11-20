package feesvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/phiguard"
)

// Audit object types. Each has the actions <type>.view, <type>.change and
// <type>.refused. An event carries ids only: a row id, the clinic id, a user
// id or a client ref, never a code, label, price, NPI or TIN.
const (
	ObjectFee       = "estimates.fee"
	ObjectIdentity  = "estimates.billing_identity"
	ObjectClinician = "estimates.clinician_billing"
	ObjectSelfPay   = "estimates.self_pay"

	ActView    = ".view"
	ActChange  = ".change"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

var (
	// ErrForbidden is returned when the actor may not do this. Its text is
	// the forbidden code only.
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrAudit is returned when a view or a refusal could not be written to
	// the audit chain. A view that cannot be audited returns nothing.
	ErrAudit = errors.New("feesvc: audit record not written")
)

// SelfPayReader tells the estimates screens whether a client needs a Good
// Faith Estimate. An unset flag reads as self-pay (S: an estimate is the safe
// default; a clinic that files claims sets the flag, and later the claims
// module's ClaimsWillBeFiled replaces this).
type SelfPayReader interface {
	IsSelfPay(ctx context.Context, tenantID string, actor authz.Actor, clientRef string) (bool, error)
}

// Service checks permission and audits every read and write of the fee
// schedule, billing identity, clinician billing and self-pay flag.
type Service struct {
	store  Store
	writer *audit.Writer
	team   authz.CareTeam
	source string
	clock  func() time.Time
}

var (
	_ estapi.FeeSchedule = (*Service)(nil)
	_ SelfPayReader      = (*Service)(nil)
)

// NewService returns a Service over store that audits with w. team answers
// care-team questions for the self-pay flag; a nil team means no clinician
// is on any care team. source is the audit events' Source label.
func NewService(store Store, w *audit.Writer, team authz.CareTeam, source string) (*Service, error) {
	if store == nil || w == nil {
		return nil, errors.New("feesvc: store and audit writer are required")
	}
	return &Service{store: store, writer: w, team: team, source: source, clock: time.Now}, nil
}

// staff is the floor every rule starts from: an enabled member of a clinic,
// with a user id and a known role, who has passed MFA.
func staff(a authz.Actor) bool {
	if a.Disabled || !a.MFAVerified || a.UserID == "" || a.TenantID == "" {
		return false
	}
	switch a.Role {
	case authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk:
		return true
	}
	return false
}

func admin(a authz.Actor) bool { return staff(a) && a.Role == authz.RoleAdmin }

// mayClinician: admin, or the clinician themself.
func mayClinician(a authz.Actor, userID string) bool {
	return admin(a) || (staff(a) && a.Role == authz.RoleClinician && a.UserID == userID)
}

// maySelfPay: admin, front desk, or a clinician on the client's care team.
func (s *Service) maySelfPay(a authz.Actor, clientRef string) bool {
	if !staff(a) {
		return false
	}
	switch a.Role {
	case authz.RoleAdmin, authz.RoleFrontDesk:
		return true
	case authz.RoleClinician:
		return s.team != nil && s.team.OnCareTeam(a.TenantID, a.UserID, clientRef)
	}
	return false
}

func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func (s *Service) event(a authz.Actor, object, act, objectID, outcome string) audit.Event {
	return audit.Event{
		TenantID:    a.TenantID,
		ActorUserID: a.UserID,
		Action:      object + act,
		ObjectType:  object,
		ObjectID:    objectID,
		Outcome:     outcome,
		Source:      s.source,
		At:          stamp(s.clock()),
	}
}

// record writes straight to the chain.
func (s *Service) record(ctx context.Context, a authz.Actor, object, act, objectID, outcome string) error {
	if a.TenantID == "" {
		return ErrAudit
	}
	if err := s.writer.Record(ctx, s.event(a, object, act, objectID, outcome)); err != nil {
		return ErrAudit
	}
	return nil
}

// refuse audits a refusal and returns cause (ErrForbidden or a validation
// sentinel).
func (s *Service) refuse(ctx context.Context, a authz.Actor, object, objectID string, cause error) error {
	if err := s.record(ctx, a, object, ActRefused, objectID, OutcomeDenied); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// viewed audits a read. On a store error it records outcome error and
// returns that error; on success it returns nil only if the view was
// recorded.
func (s *Service) viewed(ctx context.Context, a authz.Actor, object, objectID string, storeErr error) error {
	if storeErr != nil {
		if aerr := s.record(ctx, a, object, ActView, objectID, OutcomeError); aerr != nil {
			return errors.Join(storeErr, aerr)
		}
		return storeErr
	}
	return s.record(ctx, a, object, ActView, objectID, OutcomeAllowed)
}

// changed runs a store write that saves ev with it. When the store refuses,
// a record with outcome error goes straight to the chain, best effort.
func (s *Service) changed(ctx context.Context, a authz.Actor, object, objectID string, write func(audit.Event) error) error {
	ev := s.event(a, object, ActChange, objectID, OutcomeAllowed)
	if err := write(ev); err != nil {
		_ = s.record(ctx, a, object, ActChange, objectID, OutcomeError)
		return err
	}
	return nil
}

// ListFees returns every fee entry of the actor's clinic, retired ones too.
// Admin, clinician and front desk may read it.
func (s *Service) ListFees(ctx context.Context, a authz.Actor) ([]estimates.FeeEntry, error) {
	if !staff(a) {
		return nil, s.refuse(ctx, a, ObjectFee, a.TenantID, ErrForbidden)
	}
	list, err := s.store.ListFees(ctx, a.TenantID)
	if err := s.viewed(ctx, a, ObjectFee, a.TenantID, err); err != nil {
		return nil, err
	}
	return list, nil
}

// PutFee adds an entry (ID empty) or replaces one, in the actor's clinic.
// Admin only. Saving with Active false retires the entry. It returns the
// entry as saved.
func (s *Service) PutFee(ctx context.Context, a authz.Actor, f estimates.FeeEntry) (estimates.FeeEntry, error) {
	objectID := f.ID
	if objectID == "" || !ids.IsUUID(objectID) {
		objectID = a.TenantID
	}
	if !admin(a) {
		return estimates.FeeEntry{}, s.refuse(ctx, a, ObjectFee, objectID, ErrForbidden)
	}
	f.TenantID = a.TenantID
	if err := f.Validate(); err != nil {
		return estimates.FeeEntry{}, s.refuse(ctx, a, ObjectFee, objectID, err)
	}
	insert := f.ID == ""
	if insert {
		id, err := ids.NewUUID()
		if err != nil {
			return estimates.FeeEntry{}, err
		}
		f.ID = id
	} else if !ids.IsUUID(f.ID) {
		return estimates.FeeEntry{}, s.refuse(ctx, a, ObjectFee, objectID, ErrNotFound)
	}
	err := s.changed(ctx, a, ObjectFee, f.ID, func(ev audit.Event) error {
		if insert {
			return s.store.InsertFee(ctx, f, ev)
		}
		return s.store.UpdateFee(ctx, f, ev)
	})
	if err != nil {
		return estimates.FeeEntry{}, err
	}
	return f, nil
}

// GetIdentity returns the clinic's billing identity, and false when it is
// not set. Admin, clinician and front desk may read it.
func (s *Service) GetIdentity(ctx context.Context, a authz.Actor) (estimates.BillingIdentity, bool, error) {
	if !staff(a) {
		return estimates.BillingIdentity{}, false, s.refuse(ctx, a, ObjectIdentity, a.TenantID, ErrForbidden)
	}
	b, ok, err := s.store.GetIdentity(ctx, a.TenantID)
	if err := s.viewed(ctx, a, ObjectIdentity, a.TenantID, err); err != nil {
		return estimates.BillingIdentity{}, false, err
	}
	return b, ok, nil
}

// PutIdentity sets the clinic's billing identity. Admin only. The TIN is
// stored as 9 digits.
func (s *Service) PutIdentity(ctx context.Context, a authz.Actor, b estimates.BillingIdentity) error {
	if !admin(a) {
		return s.refuse(ctx, a, ObjectIdentity, a.TenantID, ErrForbidden)
	}
	b.TenantID = a.TenantID
	if err := b.Validate(); err != nil {
		return s.refuse(ctx, a, ObjectIdentity, a.TenantID, err)
	}
	b.TIN = estimates.NormalizeTIN(b.TIN)
	return s.changed(ctx, a, ObjectIdentity, a.TenantID, func(ev audit.Event) error {
		return s.store.PutIdentity(ctx, b, ev)
	})
}

// GetClinician returns a clinician's billing details, and false when they
// are not set. Admin, or the clinician themself.
func (s *Service) GetClinician(ctx context.Context, a authz.Actor, userID string) (estimates.ClinicianBilling, bool, error) {
	if !ids.IsUUID(userID) {
		return estimates.ClinicianBilling{}, false, s.refuse(ctx, a, ObjectClinician, a.TenantID, estimates.ErrClinician)
	}
	if !mayClinician(a, userID) {
		return estimates.ClinicianBilling{}, false, s.refuse(ctx, a, ObjectClinician, userID, ErrForbidden)
	}
	c, ok, err := s.store.GetClinician(ctx, a.TenantID, userID)
	if err := s.viewed(ctx, a, ObjectClinician, userID, err); err != nil {
		return estimates.ClinicianBilling{}, false, err
	}
	return c, ok, nil
}

// PutClinician sets a clinician's billing details. Admin, or the clinician
// themself.
func (s *Service) PutClinician(ctx context.Context, a authz.Actor, c estimates.ClinicianBilling) error {
	objectID := c.UserID
	if !ids.IsUUID(objectID) {
		objectID = a.TenantID
	}
	if !mayClinician(a, c.UserID) {
		return s.refuse(ctx, a, ObjectClinician, objectID, ErrForbidden)
	}
	c.TenantID = a.TenantID
	if err := c.Validate(); err != nil {
		return s.refuse(ctx, a, ObjectClinician, objectID, err)
	}
	return s.changed(ctx, a, ObjectClinician, c.UserID, func(ev audit.Event) error {
		return s.store.PutClinician(ctx, c, ev)
	})
}

// GetSelfPay returns a client's self-pay flag and whether it is set. Admin,
// front desk, or a clinician on the client's care team.
func (s *Service) GetSelfPay(ctx context.Context, a authz.Actor, clientRef string) (selfPay, set bool, err error) {
	if !ids.IsUUID(clientRef) {
		return false, false, s.refuse(ctx, a, ObjectSelfPay, a.TenantID, estimates.ErrClientRef)
	}
	if !s.maySelfPay(a, clientRef) {
		return false, false, s.refuse(ctx, a, ObjectSelfPay, clientRef, ErrForbidden)
	}
	v, ok, err := s.store.GetSelfPay(ctx, a.TenantID, clientRef)
	if err := s.viewed(ctx, a, ObjectSelfPay, clientRef, err); err != nil {
		return false, false, err
	}
	return v, ok, nil
}

// PutSelfPay sets a client's self-pay flag, with GetSelfPay's rule.
func (s *Service) PutSelfPay(ctx context.Context, a authz.Actor, clientRef string, selfPay bool) error {
	if !ids.IsUUID(clientRef) {
		return s.refuse(ctx, a, ObjectSelfPay, a.TenantID, estimates.ErrClientRef)
	}
	if !s.maySelfPay(a, clientRef) {
		return s.refuse(ctx, a, ObjectSelfPay, clientRef, ErrForbidden)
	}
	return s.changed(ctx, a, ObjectSelfPay, clientRef, func(ev audit.Event) error {
		return s.store.PutSelfPay(ctx, a.TenantID, clientRef, selfPay, ev)
	})
}

// IsSelfPay implements SelfPayReader: an unset flag reads as true.
func (s *Service) IsSelfPay(ctx context.Context, tenantID string, a authz.Actor, clientRef string) (bool, error) {
	if tenantID != a.TenantID {
		return false, s.refuse(ctx, a, ObjectSelfPay, a.TenantID, ErrForbidden)
	}
	v, set, err := s.GetSelfPay(ctx, a, clientRef)
	if err != nil {
		return false, err
	}
	return v || !set, nil
}

func service(f estimates.FeeEntry) estapi.FeeService {
	return estapi.FeeService{Code: f.Code, Label: f.Label, PriceCents: f.PriceCents, DefaultUnits: f.DefaultUnits, Active: f.Active}
}

// readable is the read rule of estapi.FeeSchedule: staff of tenantID.
func readable(tenantID string, a authz.Actor) bool { return staff(a) && tenantID == a.TenantID }

// ListServices implements estapi.FeeSchedule: the active entries.
func (s *Service) ListServices(ctx context.Context, tenantID string, a authz.Actor) ([]estapi.FeeService, error) {
	if !readable(tenantID, a) {
		return nil, s.refuse(ctx, a, ObjectFee, a.TenantID, ErrForbidden)
	}
	list, err := s.store.ListFees(ctx, a.TenantID)
	if err := s.viewed(ctx, a, ObjectFee, a.TenantID, err); err != nil {
		return nil, err
	}
	var out []estapi.FeeService
	for _, f := range list {
		if f.Active {
			out = append(out, service(f))
		}
	}
	return out, nil
}

// GetService implements estapi.FeeSchedule: the active entry for code.
func (s *Service) GetService(ctx context.Context, tenantID string, a authz.Actor, code string) (estapi.FeeService, error) {
	if !readable(tenantID, a) {
		return estapi.FeeService{}, s.refuse(ctx, a, ObjectFee, a.TenantID, ErrForbidden)
	}
	if !estapi.ValidServiceCode(code) {
		if err := s.viewed(ctx, a, ObjectFee, a.TenantID, nil); err != nil {
			return estapi.FeeService{}, err
		}
		return estapi.FeeService{}, ErrNotFound
	}
	f, err := s.store.GetFeeByCode(ctx, a.TenantID, code)
	objectID := a.TenantID
	if err == nil {
		objectID = f.ID
	}
	if errors.Is(err, ErrNotFound) {
		if aerr := s.viewed(ctx, a, ObjectFee, objectID, nil); aerr != nil {
			return estapi.FeeService{}, aerr
		}
		return estapi.FeeService{}, ErrNotFound
	}
	if err := s.viewed(ctx, a, ObjectFee, objectID, err); err != nil {
		return estapi.FeeService{}, err
	}
	return service(f), nil
}

// PriceForAppointmentType implements estapi.FeeSchedule.
func (s *Service) PriceForAppointmentType(ctx context.Context, tenantID string, a authz.Actor, appointmentTypeID string) (estapi.FeeService, bool, error) {
	if !readable(tenantID, a) {
		return estapi.FeeService{}, false, s.refuse(ctx, a, ObjectFee, a.TenantID, ErrForbidden)
	}
	if !ids.IsUUID(appointmentTypeID) {
		if err := s.viewed(ctx, a, ObjectFee, a.TenantID, nil); err != nil {
			return estapi.FeeService{}, false, err
		}
		return estapi.FeeService{}, false, nil
	}
	f, ok, err := s.store.GetFeeByAppointmentType(ctx, a.TenantID, appointmentTypeID)
	objectID := appointmentTypeID
	if ok {
		objectID = f.ID
	}
	if err := s.viewed(ctx, a, ObjectFee, objectID, err); err != nil {
		return estapi.FeeService{}, false, err
	}
	if !ok {
		return estapi.FeeService{}, false, nil
	}
	return service(f), true, nil
}
