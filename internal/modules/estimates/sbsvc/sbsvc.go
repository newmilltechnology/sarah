package sbsvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/docs"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// Audit object type and actions. Events carry ids only.
const (
	ObjectSuperbill = "estimates.superbill"

	ActIssue   = ".issue"
	ActView    = ".view"
	ActRefused = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

var (
	// ErrForbidden: the actor may not do this. Its text is the code only.
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrAudit: a view or refusal could not be written to the chain.
	ErrAudit = errors.New("sbsvc: audit record not written")
	// ErrNoBillingIdentity: the clinic has not set its billing identity.
	ErrNoBillingIdentity = errors.New("sbsvc: the clinic billing identity is not set")
	// ErrNoClinicianBilling: a line names a clinician whose NPI is not set.
	ErrNoClinicianBilling = errors.New("sbsvc: a rendering clinician has no billing details")
)

// ClientReader reads the client's name, date of birth and postal address
// from the Client Record, as the actor, for the superbill snapshot.
type ClientReader interface {
	NameDOBAddress(ctx context.Context, a authz.Actor, clientRef string) (name string, dob estapi.Date, address string, err error)
}

// Directory gives a staff member's display name.
type Directory interface {
	DisplayName(ctx context.Context, tenantID, userID string) (string, bool, error)
}

// Publisher sends the module's events; best effort.
type Publisher interface {
	Publish(ctx context.Context, e estapi.DocEvent) error
}

// Config is what NewService needs. Publisher and CareTeam may be nil; Loc
// is the clinic's time zone for the issue date (UTC when nil).
type Config struct {
	Store     Store
	Fees      feesvc.Store
	Clients   ClientReader
	Directory Directory
	CareTeam  authz.CareTeam
	Settings  *settings.Settings
	Writer    *audit.Writer
	Publisher Publisher
	Source    string
	Loc       *time.Location
}

// Service issues and shows superbills.
type Service struct {
	c     Config
	clock func() time.Time
}

// NewService checks cfg and returns a Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Fees == nil || cfg.Clients == nil || cfg.Directory == nil || cfg.Settings == nil || cfg.Writer == nil {
		return nil, errors.New("sbsvc: store, fees, clients, directory, settings and audit writer are required")
	}
	if cfg.Loc == nil {
		cfg.Loc = time.UTC
	}
	return &Service{c: cfg, clock: time.Now}, nil
}

// InputLine is one service on the superbill: who rendered it, the
// appointment it came from, and what was paid (from the payments module).
type InputLine struct {
	RenderingClinicianID string
	AppointmentRef       string
	Line                 estapi.ServiceLine
	Label                string
	PaidCents            int64
}

// IssueInput is a reviewed superbill.
type IssueInput struct {
	ClientRef  string
	PeriodFrom estapi.Date
	PeriodTo   estapi.Date
	Diagnoses  []string
	Lines      []InputLine
}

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

func (s *Service) onTeam(a authz.Actor, clientRef string) bool {
	return s.c.CareTeam != nil && s.c.CareTeam.OnCareTeam(a.TenantID, a.UserID, clientRef)
}

func (s *Service) mayView(a authz.Actor, clientRef string) bool {
	if !staff(a) {
		return false
	}
	return a.Role != authz.RoleClinician || s.onTeam(a, clientRef)
}

// mayIssue mirrors the estimate rule: the module on; admin; clinician on the
// care team; front desk when the clinic allows it and there are no
// diagnosis codes.
func (s *Service) mayIssue(ctx context.Context, a authz.Actor, clientRef string, hasDiagnoses bool) (bool, error) {
	if !staff(a) {
		return false, nil
	}
	on, err := s.c.Settings.Bool(ctx, a.TenantID, estimates.SettingEnabled)
	if err != nil || !on {
		return false, err
	}
	switch a.Role {
	case authz.RoleAdmin:
		return true, nil
	case authz.RoleClinician:
		return s.onTeam(a, clientRef), nil
	case authz.RoleFrontDesk:
		if hasDiagnoses {
			return false, nil
		}
		return s.c.Settings.Bool(ctx, a.TenantID, estimates.SettingFrontDeskIssue)
	}
	return false, nil
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

func (s *Service) event(a authz.Actor, act, objectID, outcome string, at time.Time) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: ObjectSuperbill + act, ObjectType: ObjectSuperbill,
		ObjectID: objectID, Outcome: outcome, Source: s.c.Source, At: at}
}

func (s *Service) record(ctx context.Context, a authz.Actor, act, objectID, outcome string) error {
	if a.TenantID == "" {
		return ErrAudit
	}
	if err := s.c.Writer.Record(ctx, s.event(a, act, objectID, outcome, s.now())); err != nil {
		return ErrAudit
	}
	return nil
}

func (s *Service) refuse(ctx context.Context, a authz.Actor, objectID string, cause error) error {
	if err := s.record(ctx, a, ActRefused, objectID, OutcomeDenied); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (s *Service) viewed(ctx context.Context, a authz.Actor, objectID string, storeErr error) error {
	if storeErr != nil {
		if aerr := s.record(ctx, a, ActView, objectID, OutcomeError); aerr != nil {
			return errors.Join(storeErr, aerr)
		}
		return storeErr
	}
	return s.record(ctx, a, ActView, objectID, OutcomeAllowed)
}

// Issue validates, renders and saves a superbill, and returns it with its
// page.
func (s *Service) Issue(ctx context.Context, a authz.Actor, in IssueInput) (estimates.Superbill, []byte, error) {
	if !ids.IsUUID(in.ClientRef) {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, a.TenantID, estimates.ErrClientRef)
	}
	ok, err := s.mayIssue(ctx, a, in.ClientRef, len(in.Diagnoses) > 0)
	if err != nil {
		return estimates.Superbill{}, nil, err
	}
	if !ok {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, ErrForbidden)
	}
	name, dob, address, err := s.c.Clients.NameDOBAddress(ctx, a, in.ClientRef)
	if err != nil {
		return estimates.Superbill{}, nil, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return estimates.Superbill{}, nil, err
	}
	at := s.now()
	sb := estimates.Superbill{ID: id, TenantID: a.TenantID, ClientRef: in.ClientRef, ClientName: name, ClientDOB: dob,
		ClientAddress: address, PeriodFrom: in.PeriodFrom, PeriodTo: in.PeriodTo, Diagnoses: in.Diagnoses, IssuedAt: &at}
	providers := map[string]docs.Provider{}
	for _, l := range in.Lines {
		if !ids.IsUUID(l.RenderingClinicianID) {
			return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, estimates.ErrClinician)
		}
		if l.AppointmentRef != "" && !ids.IsUUID(l.AppointmentRef) {
			return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, estimates.ErrAppointment)
		}
		p, ok := providers[l.RenderingClinicianID]
		if !ok {
			cb, found, err := s.c.Fees.GetClinician(ctx, a.TenantID, l.RenderingClinicianID)
			if err != nil {
				return estimates.Superbill{}, nil, err
			}
			dn, named, err := s.c.Directory.DisplayName(ctx, a.TenantID, l.RenderingClinicianID)
			if err != nil {
				return estimates.Superbill{}, nil, err
			}
			if !found || !named {
				return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoClinicianBilling)
			}
			p = docs.Provider{ID: cb.UserID, Name: dn, NPI: cb.NPI, LicenceType: cb.LicenceType, LicenceState: cb.LicenceState}
			providers[l.RenderingClinicianID] = p
		}
		line := l.Line
		line.RenderingNPI = p.NPI
		sb.Lines = append(sb.Lines, estimates.SuperbillLine{AppointmentRef: l.AppointmentRef, Line: line, Label: l.Label, PaidCents: l.PaidCents})
	}
	if err := sb.ValidateForIssue(); err != nil {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, err)
	}
	b, found, err := s.c.Fees.GetIdentity(ctx, a.TenantID)
	if err != nil {
		return estimates.Superbill{}, nil, err
	}
	if !found {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoBillingIdentity)
	}
	clinic, err := docs.ClinicFrom(b)
	if err != nil {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoBillingIdentity)
	}
	page, err := docs.RenderSuperbill(sb, clinic, providers, estapi.DateOf(at, s.c.Loc))
	if err != nil {
		return estimates.Superbill{}, nil, s.refuse(ctx, a, in.ClientRef, err)
	}
	sb.DocSHA256 = docs.SHA256Hex(page)
	if err := s.c.Store.Save(ctx, sb, page, []audit.Event{s.event(a, ActIssue, sb.ID, OutcomeAllowed, at)}); err != nil {
		_ = s.record(ctx, a, ActIssue, sb.ID, OutcomeError)
		return estimates.Superbill{}, nil, err
	}
	if s.c.Publisher != nil {
		// Best effort, see Publisher.
		_ = s.c.Publisher.Publish(ctx, estapi.DocEvent{Name: estapi.EventSuperbillIssued, TenantID: sb.TenantID,
			ClientID: sb.ClientRef, DocumentID: sb.ID, At: at})
	}
	sb.CreatedAt = at
	return sb, page, nil
}

func minimum(a authz.Actor, sb estimates.Superbill) estimates.Superbill {
	if a.Role != authz.RoleFrontDesk {
		return sb
	}
	sb.Diagnoses = nil
	for i := range sb.Lines {
		sb.Lines[i].Line.DiagPointers = nil
	}
	return sb
}

func (s *Service) load(ctx context.Context, a authz.Actor, id string) (estimates.Superbill, error) {
	if !staff(a) {
		return estimates.Superbill{}, s.refuse(ctx, a, a.TenantID, ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return estimates.Superbill{}, s.refuse(ctx, a, a.TenantID, ErrNotFound)
	}
	sb, err := s.c.Store.Get(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) {
		return estimates.Superbill{}, s.refuse(ctx, a, id, ErrNotFound)
	}
	if err != nil {
		return estimates.Superbill{}, s.viewed(ctx, a, id, err)
	}
	if !s.mayView(a, sb.ClientRef) {
		return estimates.Superbill{}, s.refuse(ctx, a, id, ErrNotFound)
	}
	return sb, nil
}

// Get returns one superbill; front desk sees it without diagnosis codes.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (estimates.Superbill, error) {
	sb, err := s.load(ctx, a, id)
	if err != nil {
		return estimates.Superbill{}, err
	}
	if err := s.viewed(ctx, a, id, nil); err != nil {
		return estimates.Superbill{}, err
	}
	return minimum(a, sb), nil
}

// ListForClient returns a client's superbills, newest first.
func (s *Service) ListForClient(ctx context.Context, a authz.Actor, clientRef string) ([]estimates.Superbill, error) {
	if !ids.IsUUID(clientRef) {
		return nil, s.refuse(ctx, a, a.TenantID, estimates.ErrClientRef)
	}
	if !s.mayView(a, clientRef) {
		return nil, s.refuse(ctx, a, clientRef, ErrForbidden)
	}
	list, err := s.c.Store.ListForClient(ctx, a.TenantID, clientRef)
	if err := s.viewed(ctx, a, clientRef, err); err != nil {
		return nil, err
	}
	for i := range list {
		list[i] = minimum(a, list[i])
	}
	return list, nil
}

// Page returns the exact page a superbill was issued with. Front desk may
// not have the page of a superbill that carries diagnosis codes.
func (s *Service) Page(ctx context.Context, a authz.Actor, id string) ([]byte, error) {
	sb, err := s.load(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if a.Role == authz.RoleFrontDesk && len(sb.Diagnoses) > 0 {
		return nil, s.refuse(ctx, a, id, ErrForbidden)
	}
	page, err := s.c.Store.Page(ctx, a.TenantID, id)
	if err := s.viewed(ctx, a, id, err); err != nil {
		return nil, err
	}
	return page, nil
}
