package gfesvc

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
	ObjectGFE = "estimates.gfe"

	ActIssue     = ".issue"
	ActSupersede = ".supersede"
	ActView      = ".view"
	ActRefused   = ".refused"

	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeError   = "error"
)

var (
	// ErrForbidden: the actor may not do this. Its text is the code only.
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	// ErrAudit: a view or refusal could not be written to the chain. A view
	// that cannot be audited returns nothing.
	ErrAudit = errors.New("gfesvc: audit record not written")
	// ErrDelivery: delivery must be "paper" or "electronic".
	ErrDelivery = errors.New("gfesvc: delivery must be paper or electronic")
	// ErrNoBillingIdentity: the clinic has not set its billing identity, so
	// no estimate can name it.
	ErrNoBillingIdentity = errors.New("gfesvc: the clinic billing identity is not set")
	// ErrNoClinicianBilling: a line names a clinician whose NPI is not set.
	ErrNoClinicianBilling = errors.New("gfesvc: a rendering clinician has no billing details")
)

// ClientReader reads the client's name and date of birth from the Client
// Record, as the actor, for the snapshot printed on the estimate.
type ClientReader interface {
	NameAndDOB(ctx context.Context, a authz.Actor, clientRef string) (name string, dob estapi.Date, err error)
}

// Directory gives a staff member's display name for the estimate.
type Directory interface {
	DisplayName(ctx context.Context, tenantID, userID string) (string, bool, error)
}

// Publisher sends the module's events to other modules. Publishing is best
// effort: the estimate is issued whether or not it succeeds.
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

// Service issues and shows Good Faith Estimates.
type Service struct {
	c     Config
	clock func() time.Time
}

// NewService checks cfg and returns a Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Fees == nil || cfg.Clients == nil || cfg.Directory == nil || cfg.Settings == nil || cfg.Writer == nil {
		return nil, errors.New("gfesvc: store, fees, clients, directory, settings and audit writer are required")
	}
	if cfg.Loc == nil {
		cfg.Loc = time.UTC
	}
	return &Service{c: cfg, clock: time.Now}, nil
}

// IssueInput is a reviewed draft. Lines carry their rendering clinician;
// an empty RenderingNPI is filled from the clinician's billing details.
type IssueInput struct {
	ClientRef      string
	PrimaryService string
	ScheduledOn    *estapi.Date
	Recurring      *estimates.RecurringScope
	Diagnoses      []string
	Lines          []estimates.GFELine
	DueBy          *estapi.Date
	Delivery       string
	SupersedesID   string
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

// mayView: admin and front desk, or a clinician on the client's care team.
func (s *Service) mayView(a authz.Actor, clientRef string) bool {
	if !staff(a) {
		return false
	}
	return a.Role != authz.RoleClinician || s.onTeam(a, clientRef)
}

// mayIssue: the module is on for the clinic, and the actor is an admin, a
// clinician on the care team, or front desk when the clinic allows it and
// the estimate has no diagnosis codes (minimum necessary).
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

func (s *Service) event(a authz.Actor, act, objectID, outcome string, at time.Time) audit.Event {
	return audit.Event{TenantID: a.TenantID, ActorUserID: a.UserID, Action: ObjectGFE + act, ObjectType: ObjectGFE,
		ObjectID: objectID, Outcome: outcome, Source: s.c.Source, At: at}
}

func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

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

// Issue validates, renders and saves an estimate, and supersedes the one it
// replaces. It returns the issued estimate and its page.
func (s *Service) Issue(ctx context.Context, a authz.Actor, in IssueInput) (estimates.GFE, []byte, error) {
	if !ids.IsUUID(in.ClientRef) {
		return estimates.GFE{}, nil, s.refuse(ctx, a, a.TenantID, estimates.ErrClientRef)
	}
	ok, err := s.mayIssue(ctx, a, in.ClientRef, len(in.Diagnoses) > 0)
	if err != nil {
		return estimates.GFE{}, nil, err
	}
	if !ok {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrForbidden)
	}
	if in.Delivery != "paper" && in.Delivery != "electronic" {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrDelivery)
	}
	name, dob, err := s.c.Clients.NameAndDOB(ctx, a, in.ClientRef)
	if err != nil {
		return estimates.GFE{}, nil, err
	}
	id, err := ids.NewUUID()
	if err != nil {
		return estimates.GFE{}, nil, err
	}
	at := s.now()
	g := estimates.GFE{
		ID: id, TenantID: a.TenantID, ClientRef: in.ClientRef, ClientName: name, ClientDOB: dob,
		PrimaryService: in.PrimaryService, ScheduledOn: in.ScheduledOn, Recurring: in.Recurring,
		Diagnoses: in.Diagnoses, Status: estimates.Issued, DueBy: in.DueBy, IssuedAt: &at,
		Delivery: in.Delivery, SupersedesID: in.SupersedesID,
	}
	providers := map[string]docs.Provider{}
	for _, l := range in.Lines {
		if !ids.IsUUID(l.RenderingClinicianID) {
			return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, estimates.ErrClinician)
		}
		p, ok := providers[l.RenderingClinicianID]
		if !ok {
			cb, found, err := s.c.Fees.GetClinician(ctx, a.TenantID, l.RenderingClinicianID)
			if err != nil {
				return estimates.GFE{}, nil, err
			}
			if !found {
				return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoClinicianBilling)
			}
			name, found, err := s.c.Directory.DisplayName(ctx, a.TenantID, l.RenderingClinicianID)
			if err != nil {
				return estimates.GFE{}, nil, err
			}
			if !found {
				return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoClinicianBilling)
			}
			p = docs.Provider{ID: cb.UserID, Name: name, NPI: cb.NPI, LicenceType: cb.LicenceType, LicenceState: cb.LicenceState}
			providers[l.RenderingClinicianID] = p
		}
		if l.Line.RenderingNPI == "" {
			l.Line.RenderingNPI = p.NPI
		}
		g.Lines = append(g.Lines, l)
	}
	if err := g.ValidateForIssue(); err != nil {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, err)
	}
	if g.SupersedesID != "" {
		old, err := s.c.Store.Get(ctx, a.TenantID, g.SupersedesID)
		if err != nil || old.Status != estimates.Issued || old.ClientRef != g.ClientRef {
			return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNotSupersedable)
		}
	}
	b, found, err := s.c.Fees.GetIdentity(ctx, a.TenantID)
	if err != nil {
		return estimates.GFE{}, nil, err
	}
	if !found {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoBillingIdentity)
	}
	clinic, err := docs.ClinicFrom(b)
	if err != nil {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, ErrNoBillingIdentity)
	}
	page, err := docs.RenderGFE(g, clinic, providers, estapi.DateOf(at, s.c.Loc))
	if err != nil {
		return estimates.GFE{}, nil, s.refuse(ctx, a, in.ClientRef, err)
	}
	g.DocSHA256 = docs.SHA256Hex(page)
	events := []audit.Event{s.event(a, ActIssue, g.ID, OutcomeAllowed, at)}
	if g.SupersedesID != "" {
		events = append(events, s.event(a, ActSupersede, g.SupersedesID, OutcomeAllowed, at))
	}
	if err := s.c.Store.SaveIssued(ctx, g, page, events); err != nil {
		_ = s.record(ctx, a, ActIssue, g.ID, OutcomeError)
		return estimates.GFE{}, nil, err
	}
	s.publish(ctx, estapi.EventGFEIssued, g.TenantID, g.ClientRef, g.ID, at)
	if g.SupersedesID != "" {
		s.publish(ctx, estapi.EventGFESuperseded, g.TenantID, g.ClientRef, g.SupersedesID, at)
	}
	g.CreatedAt, g.UpdatedAt = at, at
	return g, page, nil
}

func (s *Service) publish(ctx context.Context, name, tenantID, clientRef, docID string, at time.Time) {
	if s.c.Publisher == nil {
		return
	}
	// Best effort, see Publisher.
	_ = s.c.Publisher.Publish(ctx, estapi.DocEvent{Name: name, TenantID: tenantID, ClientID: clientRef, DocumentID: docID, At: at})
}

// minimum strips the diagnosis codes for front desk (minimum necessary).
func minimum(a authz.Actor, g estimates.GFE) estimates.GFE {
	if a.Role != authz.RoleFrontDesk {
		return g
	}
	g.Diagnoses = nil
	for i := range g.Lines {
		g.Lines[i].Line.DiagPointers = nil
	}
	return g
}

// Get returns one estimate. Front desk sees it without diagnosis codes. An
// estimate the actor may not see is reported as not found.
func (s *Service) Get(ctx context.Context, a authz.Actor, id string) (estimates.GFE, error) {
	g, err := s.load(ctx, a, id)
	if err != nil {
		return estimates.GFE{}, err
	}
	if err := s.viewed(ctx, a, id, nil); err != nil {
		return estimates.GFE{}, err
	}
	return minimum(a, g), nil
}

// load reads id for a and refuses (as not found) when a may not see it.
func (s *Service) load(ctx context.Context, a authz.Actor, id string) (estimates.GFE, error) {
	if !staff(a) {
		return estimates.GFE{}, s.refuse(ctx, a, a.TenantID, ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return estimates.GFE{}, s.refuse(ctx, a, a.TenantID, ErrNotFound)
	}
	g, err := s.c.Store.Get(ctx, a.TenantID, id)
	if errors.Is(err, ErrNotFound) {
		return estimates.GFE{}, s.refuse(ctx, a, id, ErrNotFound)
	}
	if err != nil {
		return estimates.GFE{}, s.viewed(ctx, a, id, err)
	}
	if !s.mayView(a, g.ClientRef) {
		return estimates.GFE{}, s.refuse(ctx, a, id, ErrNotFound)
	}
	return g, nil
}

// ListForClient returns a client's estimates, newest first.
func (s *Service) ListForClient(ctx context.Context, a authz.Actor, clientRef string) ([]estimates.GFE, error) {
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

// Page returns the exact page an estimate was issued with, for printing or
// for a copy the client asks for. Front desk may not have the page of an
// estimate that carries diagnosis codes.
func (s *Service) Page(ctx context.Context, a authz.Actor, id string) ([]byte, error) {
	g, err := s.load(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if a.Role == authz.RoleFrontDesk && len(g.Diagnoses) > 0 {
		return nil, s.refuse(ctx, a, id, ErrForbidden)
	}
	page, err := s.c.Store.Page(ctx, a.TenantID, id)
	if err := s.viewed(ctx, a, id, err); err != nil {
		return nil, err
	}
	return page, nil
}
