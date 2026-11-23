// Package claimsvc is the Claims module's service: it creates and edits
// claims, submits them to the clinic's clearinghouse, applies what comes back
// (999, 277CA, 835), keeps payers and coverage, and answers
// ClaimsWillBeFiled for the Good Faith Estimates module.
//
// Every call takes the same path, in the module contract's order: the core
// decision through internal/guard (tenant guard, policy, authz decision,
// audit), then the module's permission table (claimperm), then the clinic's
// claims.enabled setting, then the store. Access is denied by default.
//
// One exception to "store last": a call naming a claim by id must learn the
// claim's client before the core can decide, because a clinician's access
// depends on being on that client's care team. The claim is read first, kept
// inside the service, and returned only after both decisions allow it; a
// missing claim and a claim the actor may not see both answer not_found.
//
// Diagnosis codes are P2 (Nicky, 2026-11-20, Work Order 000203 D3). A call
// that writes a claim's diagnoses (CreateClaim, UpdateDraft) or returns them
// (GetClaim, ListClaims) also passes a second core decision at P2 on an
// authz.ObjectClaimDiagnosis object: only an admin may write diagnoses, and
// reads follow the usual P2 rule. It runs after the P1 path above, so a call
// the permission table refuses is refused there first.
//
// Every error a caller gets is a *phiguard.ClientError holding a code only.
// Audit events carry ids and coarse labels only, never a field value.
package claimsvc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/guard"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/ack"
	"newmill-platform/internal/modules/claims/claimperm"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/x835"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
)

// The errors callers get. Each holds a code only.
var (
	ErrNotFound  = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrForbidden = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrInvalid   = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  = &phiguard.ClientError{Code: phiguard.ErrInternal}
	// ErrNotConfigured means the build cannot send claims yet: nothing
	// supplies the 837 parties (see ErrPartiesUnavailable).
	ErrNotConfigured = &phiguard.ClientError{Code: CodeNotConfigured}
)

// ErrMissingDependency is returned by New when a dependency is nil.
var ErrMissingDependency = errors.New("claimsvc: missing dependency")

// CodeNotConfigured is the code of ErrNotConfigured.
const CodeNotConfigured phiguard.Code = "claims_not_configured"

// ErrPartiesUnavailable is what a Parties returns when it has nothing to
// supply; Submit then sends nothing and answers ErrNotConfigured.
var ErrPartiesUnavailable = errors.New("claimsvc: 837 parties unavailable")

// Object types in audit events and authz objects.
const (
	objClaim    = "claims.claim"
	objClient   = "claims.client"
	objCoverage = "claims.coverage"
	objPayer    = "claims.payer"
	objBatch    = "claims.batch"
	source      = "claimsvc"
)

// Parties supplies what an 837 needs that the Claims module does not store:
// the envelope with its control numbers, the submitter and receiver, and for
// each claim the billing provider's name, address and tax id, the rendering
// provider's name, and the subscriber's and patient's names, addresses and
// dates of birth. Those are P1 PHI held elsewhere (the clinic profile, the
// Client Record module); they are used for one call and never stored or
// logged here. Control numbers must not repeat for a clinic. When the client
// is not the subscriber, Submit replaces Item's Subscriber with the coverage's
// Subscriber block (see subscriberFor); Parties still supplies the patient.
type Parties interface {
	Batch(ctx context.Context, tenantID string) (x837.Batch, error)
	Item(ctx context.Context, tenantID string, c claims.Claim) (x837.Item, error)
}

// Deps are the Service's dependencies. Now and NewID default to the clock and
// internal/ids.NewUUID.
type Deps struct {
	Store     claimstore.Store
	Policies  guard.Policies
	Writer    *audit.Writer
	Settings  *settings.Settings
	Providers map[string]clearinghouse.Provider // by claims.clearinghouse value
	Parties   Parties
	Now       func() time.Time
	NewID     func() (string, error)
}

// Service is safe for concurrent use.
type Service struct {
	d     Deps
	guard *guard.Guard
}

// New returns a Service. Every dependency except Now and NewID must be set.
func New(d Deps) (*Service, error) {
	switch {
	case d.Store == nil:
		return nil, fmt.Errorf("%w: store", ErrMissingDependency)
	case d.Policies == nil:
		return nil, fmt.Errorf("%w: policies", ErrMissingDependency)
	case d.Writer == nil:
		return nil, fmt.Errorf("%w: writer", ErrMissingDependency)
	case d.Settings == nil:
		return nil, fmt.Errorf("%w: settings", ErrMissingDependency)
	case d.Parties == nil:
		return nil, fmt.Errorf("%w: parties", ErrMissingDependency)
	}
	g, err := guard.New(d.Policies, d.Writer, source)
	if err != nil {
		return nil, err
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewID == nil {
		d.NewID = ids.NewUUID
	}
	return &Service{d: d, guard: g}, nil
}

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

// record writes one module event. A failed write fails the call closed.
func (s *Service) record(ctx context.Context, tenantID string, actor authz.Actor, action, objType, objID, outcome string) error {
	err := s.d.Writer.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actor.UserID, Action: action,
		ObjectType: objType, ObjectID: objID, Outcome: outcome, Source: source,
	})
	if err != nil {
		return ErrInternal
	}
	return nil
}

// check is the shared authorization path. requireEnabled refuses the call
// when the clinic has the module off; ClaimsWillBeFiled passes false and
// reads the setting itself.
func (s *Service) check(ctx context.Context, tenantID string, actor authz.Actor, act authz.Action,
	obj authz.Object, class phiguard.Class, action claimperm.Action, hidden, requireEnabled bool) error {
	obj.TenantID = tenantID
	if err := s.guard.Check(ctx, tenantID, actor, act, obj, class, guard.CheckOptions{Hidden: hidden}); err != nil {
		return err
	}
	policy, err := s.d.Policies.Policy(ctx, tenantID)
	if err != nil {
		_ = s.record(ctx, tenantID, actor, "claims.policy", obj.Type, obj.ID, guard.OutcomeError)
		return ErrInternal
	}
	onTeam := obj.ClientRef != "" && policy.CareTeam != nil && policy.CareTeam.OnCareTeam(tenantID, actor.UserID, obj.ClientRef)
	if !claimperm.Allowed(actor.Role, onTeam, action) {
		if err := s.record(ctx, tenantID, actor, "claims.permission."+string(action), obj.Type, obj.ID, guard.OutcomeDenied); err != nil {
			return err
		}
		if hidden {
			return ErrNotFound
		}
		return ErrForbidden
	}
	if requireEnabled {
		on, err := s.d.Settings.Bool(ctx, tenantID, claims.SettingEnabled)
		if err != nil {
			return ErrInternal
		}
		if !on {
			if err := s.record(ctx, tenantID, actor, "claims.module_off", obj.Type, obj.ID, guard.OutcomeDenied); err != nil {
				return err
			}
			return ErrForbidden
		}
	}
	return nil
}

// checkDiagnosis is the second core decision for a call that writes or
// returns a claim's diagnosis codes: P2, on an authz.ObjectClaimDiagnosis
// object naming the claim (or, for a list, the client) and its client.
func (s *Service) checkDiagnosis(ctx context.Context, tenantID string, actor authz.Actor, act authz.Action,
	objID, clientRef string, hidden bool) error {
	obj := authz.Object{TenantID: tenantID, Type: authz.ObjectClaimDiagnosis, ID: objID, ClientRef: clientRef}
	return s.guard.Check(ctx, tenantID, actor, act, obj, phiguard.P2, guard.CheckOptions{Hidden: hidden})
}

// loadClaim reads a claim before the decision (see the package comment) and
// runs the decision with its client. Missing and hidden are both not_found.
func (s *Service) loadClaim(ctx context.Context, tenantID string, actor authz.Actor, claimID string,
	act authz.Action, action claimperm.Action) (claims.Claim, error) {
	obj := authz.Object{TenantID: tenantID, Type: objClaim, ID: claimID}
	if actor.TenantID != tenantID || !ids.IsUUID(claimID) {
		// The guard records the cross-tenant attempt in the actor's chain.
		if err := s.guard.Check(ctx, tenantID, actor, act, obj, phiguard.P1, guard.CheckOptions{Hidden: true}); err != nil {
			return claims.Claim{}, err
		}
		return claims.Claim{}, s.guard.NotFound(ctx, tenantID, actor, obj)
	}
	c, found, err := s.d.Store.GetClaim(ctx, tenantID, claimID)
	if err != nil {
		_ = s.record(ctx, tenantID, actor, "claims.store", objClaim, claimID, guard.OutcomeError)
		return claims.Claim{}, ErrInternal
	}
	if !found {
		return claims.Claim{}, s.guard.NotFound(ctx, tenantID, actor, obj)
	}
	obj.ClientRef = c.ClientRef
	if err := s.check(ctx, tenantID, actor, act, obj, phiguard.P1, action, true, true); err != nil {
		return claims.Claim{}, err
	}
	return c, nil
}

func storeErr(err error) error {
	switch {
	case errors.Is(err, claims.ErrInvalid), errors.Is(err, claimstore.ErrNotFound), errors.Is(err, claimstore.ErrConflict):
		return ErrInvalid
	default:
		return ErrInternal
	}
}

// PutPayer creates or replaces a payer. Admin only.
func (s *Service) PutPayer(ctx context.Context, tenantID string, actor authz.Actor, p claims.Payer) error {
	obj := authz.Object{Type: objPayer, ID: p.ID}
	if err := s.check(ctx, tenantID, actor, authz.ActionWrite, obj, phiguard.P0, claimperm.ActionManagePayers, false, true); err != nil {
		return err
	}
	p.TenantID = tenantID
	if err := s.d.Store.PutPayer(ctx, p); err != nil {
		return storeErr(err)
	}
	return s.record(ctx, tenantID, actor, claims.EventPayerSaved, objPayer, p.ID, guard.OutcomeAllowed)
}

// PutCoverage creates or replaces a client's coverage.
func (s *Service) PutCoverage(ctx context.Context, tenantID string, actor authz.Actor, c claims.Coverage) error {
	obj := authz.Object{Type: objCoverage, ID: c.ID, ClientRef: c.ClientRef}
	if err := s.check(ctx, tenantID, actor, authz.ActionWrite, obj, phiguard.P1, claimperm.ActionManageCoverage, false, true); err != nil {
		return err
	}
	c.TenantID = tenantID
	now := s.now()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	if err := s.d.Store.PutCoverage(ctx, c); err != nil {
		return storeErr(err)
	}
	return s.record(ctx, tenantID, actor, claims.EventCoverageSaved, objCoverage, c.ID, guard.OutcomeAllowed)
}

// ListCoverage returns a client's coverage.
func (s *Service) ListCoverage(ctx context.Context, tenantID string, actor authz.Actor, clientRef string) ([]claims.Coverage, error) {
	obj := authz.Object{Type: objClient, ID: clientRef, ClientRef: clientRef}
	if err := s.check(ctx, tenantID, actor, authz.ActionRead, obj, phiguard.P1, claimperm.ActionViewCoverage, true, true); err != nil {
		return nil, err
	}
	out, err := s.d.Store.ListCoverage(ctx, tenantID, clientRef)
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

// ClaimsWillBeFiled reports whether claims will be filed for a client: true
// only when the clinic has the claims module on and the client has coverage
// active today. A caller the tables do not allow gets not_found, never false,
// so a refusal cannot be mistaken for self-pay.
func (s *Service) ClaimsWillBeFiled(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (bool, error) {
	obj := authz.Object{Type: objClient, ID: clientID, ClientRef: clientID}
	if err := s.check(ctx, tenantID, actor, authz.ActionRead, obj, phiguard.P1, claimperm.ActionCheckFiling, true, false); err != nil {
		return false, err
	}
	on, err := s.d.Settings.Bool(ctx, tenantID, claims.SettingEnabled)
	if err != nil {
		return false, ErrInternal
	}
	if !on {
		return false, nil
	}
	cov, err := s.d.Store.ListCoverage(ctx, tenantID, clientID)
	if err != nil {
		return false, ErrInternal
	}
	today := s.now()
	for _, c := range cov {
		if c.ActiveOn(today) {
			return true, nil
		}
	}
	return false, nil
}

// CreateClaim writes a new draft claim. The service sets the id, tenant,
// status, total (from the lines' charges, stored now and never recomputed),
// the payer's electronic id from the payer record, and the timestamps.
func (s *Service) CreateClaim(ctx context.Context, tenantID string, actor authz.Actor, c claims.Claim) (claims.Claim, error) {
	obj := authz.Object{Type: objClaim, ClientRef: c.ClientRef}
	if err := s.check(ctx, tenantID, actor, authz.ActionWrite, obj, phiguard.P1, claimperm.ActionCreateClaim, false, true); err != nil {
		return claims.Claim{}, err
	}
	if err := s.checkDiagnosis(ctx, tenantID, actor, authz.ActionWrite, "", c.ClientRef, false); err != nil {
		return claims.Claim{}, err
	}
	id, err := s.d.NewID()
	if err != nil {
		return claims.Claim{}, ErrInternal
	}
	payer, found, err := s.d.Store.GetPayer(ctx, tenantID, c.PayerRef)
	if err != nil {
		return claims.Claim{}, ErrInternal
	}
	if !found {
		return claims.Claim{}, ErrInvalid
	}
	now := s.now()
	c = c.Clone()
	c.ID, c.TenantID, c.Status, c.PayerID = id, tenantID, claims.StatusDraft, payer.PayerID
	c.TotalCents = c.Total()
	c.CreatedAt, c.UpdatedAt = now, now
	if err := c.Validate(); err != nil {
		return claims.Claim{}, ErrInvalid
	}
	if err := s.d.Store.InsertClaim(ctx, c); err != nil {
		return claims.Claim{}, storeErr(err)
	}
	if err := s.record(ctx, tenantID, actor, claims.EventClaimCreated, objClaim, c.ID, guard.OutcomeAllowed); err != nil {
		return claims.Claim{}, err
	}
	return c.Clone(), nil
}

// UpdateDraft replaces the content of a draft claim. The client, id, status
// and creation time cannot change; a claim that is not a draft is invalid.
func (s *Service) UpdateDraft(ctx context.Context, tenantID string, actor authz.Actor, c claims.Claim) (claims.Claim, error) {
	old, err := s.loadClaim(ctx, tenantID, actor, c.ID, authz.ActionWrite, claimperm.ActionEditClaim)
	if err != nil {
		return claims.Claim{}, err
	}
	if err := s.checkDiagnosis(ctx, tenantID, actor, authz.ActionWrite, old.ID, old.ClientRef, true); err != nil {
		return claims.Claim{}, err
	}
	if old.Status != claims.StatusDraft {
		return claims.Claim{}, ErrInvalid
	}
	payer, found, err := s.d.Store.GetPayer(ctx, tenantID, c.PayerRef)
	if err != nil {
		return claims.Claim{}, ErrInternal
	}
	if !found {
		return claims.Claim{}, ErrInvalid
	}
	c = c.Clone()
	c.TenantID, c.ClientRef, c.Status, c.CreatedAt, c.PayerID = tenantID, old.ClientRef, claims.StatusDraft, old.CreatedAt, payer.PayerID
	c.TotalCents = c.Total()
	c.UpdatedAt = s.now()
	if err := c.Validate(); err != nil {
		return claims.Claim{}, ErrInvalid
	}
	ok, err := s.d.Store.UpdateDraft(ctx, c)
	if err != nil {
		return claims.Claim{}, storeErr(err)
	}
	if !ok {
		return claims.Claim{}, ErrInvalid
	}
	if err := s.record(ctx, tenantID, actor, claims.EventClaimUpdated, objClaim, c.ID, guard.OutcomeAllowed); err != nil {
		return claims.Claim{}, err
	}
	return c.Clone(), nil
}

// SetReady moves a draft to ready (ready true) or a ready claim back to draft
// (ready false). A rejected claim returns to draft with ready false.
func (s *Service) SetReady(ctx context.Context, tenantID string, actor authz.Actor, claimID string, ready bool) error {
	c, err := s.loadClaim(ctx, tenantID, actor, claimID, authz.ActionWrite, claimperm.ActionEditClaim)
	if err != nil {
		return err
	}
	to := claims.StatusDraft
	if ready {
		to = claims.StatusReady
	}
	if claims.Transition(c.Status, to) != nil {
		return ErrInvalid
	}
	return s.move(ctx, tenantID, actor, claimID, c.Status, to)
}

// move compare-and-sets a status and audits it.
func (s *Service) move(ctx context.Context, tenantID string, actor authz.Actor, claimID string, from, to claims.Status) error {
	if claims.Transition(from, to) != nil {
		return ErrInvalid
	}
	ok, err := s.d.Store.SetStatus(ctx, tenantID, claimID, from, to, s.now())
	if err != nil {
		return ErrInternal
	}
	if !ok {
		return ErrInvalid
	}
	return s.record(ctx, tenantID, actor, claims.EventClaimStatusChanged, objClaim, claimID, string(to))
}

// GetClaim returns one claim.
func (s *Service) GetClaim(ctx context.Context, tenantID string, actor authz.Actor, claimID string) (claims.Claim, error) {
	c, err := s.loadClaim(ctx, tenantID, actor, claimID, authz.ActionRead, claimperm.ActionViewClaim)
	if err != nil {
		return claims.Claim{}, err
	}
	if err := s.checkDiagnosis(ctx, tenantID, actor, authz.ActionRead, c.ID, c.ClientRef, true); err != nil {
		return claims.Claim{}, err
	}
	return c, nil
}

// ListClaims returns a client's claims.
func (s *Service) ListClaims(ctx context.Context, tenantID string, actor authz.Actor, clientRef string) ([]claims.Claim, error) {
	obj := authz.Object{Type: objClient, ID: clientRef, ClientRef: clientRef}
	if err := s.check(ctx, tenantID, actor, authz.ActionRead, obj, phiguard.P1, claimperm.ActionViewClaim, true, true); err != nil {
		return nil, err
	}
	if err := s.checkDiagnosis(ctx, tenantID, actor, authz.ActionRead, clientRef, clientRef, true); err != nil {
		return nil, err
	}
	out, err := s.d.Store.ListClaims(ctx, tenantID, clientRef)
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

// ListRemittances returns a claim's remittances.
func (s *Service) ListRemittances(ctx context.Context, tenantID string, actor authz.Actor, claimID string) ([]claims.Remittance, error) {
	if _, err := s.loadClaim(ctx, tenantID, actor, claimID, authz.ActionRead, claimperm.ActionViewRemit); err != nil {
		return nil, err
	}
	out, err := s.d.Store.ListRemittances(ctx, tenantID, claimID)
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

func (s *Service) provider(ctx context.Context, tenantID string) (string, clearinghouse.Provider, error) {
	name, err := s.d.Settings.Get(ctx, tenantID, claims.SettingClearinghouse)
	if err != nil {
		return "", nil, ErrInternal
	}
	p, ok := s.d.Providers[name]
	if !ok || p == nil {
		return "", nil, ErrInternal
	}
	return name, p, nil
}

// Submit sends ready claims to the clinic's clearinghouse as one 837, each in
// its own transaction set, records which set carried which claim, and moves
// each claim to submitted. Every claim must be ready and the actor allowed to
// submit each; nothing is sent otherwise.
func (s *Service) Submit(ctx context.Context, tenantID string, actor authz.Actor, claimIDs []string) (string, error) {
	if len(claimIDs) == 0 || len(claimIDs) > 999 {
		return "", ErrInvalid
	}
	seen := map[string]bool{}
	var list []claims.Claim
	for _, id := range claimIDs {
		if seen[id] {
			return "", ErrInvalid
		}
		seen[id] = true
		c, err := s.loadClaim(ctx, tenantID, actor, id, authz.ActionWrite, claimperm.ActionSubmitClaim)
		if err != nil {
			return "", err
		}
		if c.Status != claims.StatusReady {
			return "", ErrInvalid
		}
		list = append(list, c)
	}
	name, prov, err := s.provider(ctx, tenantID)
	if err != nil {
		return "", err
	}
	batch, err := s.d.Parties.Batch(ctx, tenantID)
	if err != nil {
		return "", s.partiesErr(ctx, tenantID, actor, err)
	}
	batch.Items = nil
	for _, c := range list {
		it, err := s.d.Parties.Item(ctx, tenantID, c)
		if err != nil {
			return "", s.partiesErr(ctx, tenantID, actor, err)
		}
		it.Claim = c
		if c.Relationship != claims.RelationshipSelf {
			sub, err := s.subscriberFor(ctx, tenantID, c)
			if err != nil {
				_ = s.record(ctx, tenantID, actor, claims.EventClaimSubmitted, objBatch, "", guard.OutcomeError)
				return "", err
			}
			it.Subscriber = x837.SubscriberPerson(sub)
		}
		batch.Items = append(batch.Items, it)
	}
	data, err := x837.Generate(batch)
	if err != nil {
		return "", ErrInvalid
	}
	sub, err := prov.Submit(ctx, tenantID, data)
	if err != nil {
		_ = s.record(ctx, tenantID, actor, claims.EventClaimSubmitted, objBatch, "", guard.OutcomeError)
		return "", ErrInternal
	}
	at := s.now()
	for i, c := range list {
		set := fmt.Sprintf("%04d", batch.FirstSetControl+i)
		if err := s.d.Store.RecordSubmission(ctx, tenantID, c.ID, sub, set, name, at); err != nil {
			return "", ErrInternal
		}
		if err := s.move(ctx, tenantID, actor, c.ID, claims.StatusReady, claims.StatusSubmitted); err != nil {
			return "", err
		}
		if err := s.record(ctx, tenantID, actor, claims.EventClaimSubmitted, objClaim, c.ID, guard.OutcomeAllowed); err != nil {
			return "", err
		}
	}
	return sub, nil
}

// subscriberFor returns the policy holder for a claim whose patient is not
// the subscriber: the Subscriber block of the client's coverage with the
// claim's payer, member id and relationship that is active on the claim's
// earliest service date. The Client Record module does not hold this person;
// the coverage does, so the 837's subscriber loop takes it from there and
// never from Parties. No such coverage makes the claim invalid to submit.
func (s *Service) subscriberFor(ctx context.Context, tenantID string, c claims.Claim) (claims.Subscriber, error) {
	list, err := s.d.Store.ListCoverage(ctx, tenantID, c.ClientRef)
	if err != nil {
		return claims.Subscriber{}, ErrInternal
	}
	day := c.Lines[0].ServiceDate
	for _, l := range c.Lines[1:] {
		if l.ServiceDate.Before(day) {
			day = l.ServiceDate
		}
	}
	for _, cov := range list {
		if cov.PayerRef == c.PayerRef && cov.MemberID == c.MemberID && cov.Relationship == c.Relationship &&
			cov.Subscriber != nil && cov.ActiveOn(day) {
			return *cov.Subscriber, nil
		}
	}
	return claims.Subscriber{}, ErrInvalid
}

// PollResult counts what Poll applied.
type PollResult struct {
	Accepted    int
	Rejected    int
	Remittances int
	Unmatched   int // statuses or payments naming no claim of this clinic
}

// Poll fetches the clinic's acknowledgements and remittances and applies
// them: a 999 that rejects a set, or a 277CA rejection, moves the claim to
// rejected; a 277CA acceptance moves it to accepted; an 835 stores the
// remittance and moves the claim to paid, partially_paid or denied.
//
// The clearinghouse hands each file over once. A file that cannot be read
// stops the poll with an invalid error, and the files fetched with it are not
// applied; with a real clearinghouse they must be kept for a retry first
// (see the module report).
func (s *Service) Poll(ctx context.Context, tenantID string, actor authz.Actor) (PollResult, error) {
	var res PollResult
	obj := authz.Object{Type: objBatch}
	if err := s.check(ctx, tenantID, actor, authz.ActionWrite, obj, phiguard.P1, claimperm.ActionPostRemit, false, true); err != nil {
		return res, err
	}
	_, prov, err := s.provider(ctx, tenantID)
	if err != nil {
		return res, err
	}
	acks, err := prov.Acknowledgements(ctx, tenantID)
	if err != nil {
		return res, ErrInternal
	}
	remits, err := prov.Remittances(ctx, tenantID)
	if err != nil {
		return res, ErrInternal
	}
	for _, f := range acks {
		if err := s.applyAck(ctx, tenantID, actor, f, &res); err != nil {
			return res, err
		}
	}
	for _, f := range remits {
		if err := s.applyRemit(ctx, tenantID, actor, f, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

// settle moves a claim to to from submitted (or from accepted for an 835)
// when the lifecycle allows it, and counts it.
func (s *Service) settle(ctx context.Context, tenantID string, actor authz.Actor, c claims.Claim, to claims.Status) error {
	if claims.Transition(c.Status, to) != nil {
		return nil // already settled, or out of order: leave it
	}
	return s.move(ctx, tenantID, actor, c.ID, c.Status, to)
}

func (s *Service) applyAck(ctx context.Context, tenantID string, actor authz.Actor, f clearinghouse.File, res *PollResult) error {
	switch f.Kind {
	case clearinghouse.Kind999:
		acks, err := ack.Parse999(f.Data)
		if err != nil {
			return ErrInvalid
		}
		for _, a := range acks {
			for _, set := range a.Sets {
				if set.Accepted {
					continue
				}
				id, ok, err := s.d.Store.ClaimBySubmission(ctx, tenantID, f.SubmissionID, set.Control)
				if err != nil {
					return ErrInternal
				}
				if !ok {
					res.Unmatched++
					continue
				}
				c, found, err := s.d.Store.GetClaim(ctx, tenantID, id)
				if err != nil || !found {
					return ErrInternal
				}
				if c.Status == claims.StatusSubmitted {
					if err := s.settle(ctx, tenantID, actor, c, claims.StatusRejected); err != nil {
						return err
					}
					res.Rejected++
				}
			}
		}
		return s.record(ctx, tenantID, actor, claims.EventAcknowledgementRead, objBatch, "", guard.OutcomeAllowed)
	case clearinghouse.Kind277CA:
		statuses, err := ack.Parse277CA(f.Data)
		if err != nil {
			return ErrInvalid
		}
		for _, st := range statuses {
			c, found, err := s.d.Store.ClaimByControlNumber(ctx, tenantID, st.PatientControlNumber)
			if err != nil {
				return ErrInternal
			}
			if !found {
				res.Unmatched++
				continue
			}
			if c.Status != claims.StatusSubmitted {
				continue
			}
			switch st.Outcome {
			case ack.OutcomeAccepted:
				if err := s.settle(ctx, tenantID, actor, c, claims.StatusAccepted); err != nil {
					return err
				}
				res.Accepted++
			case ack.OutcomeRejected:
				if err := s.settle(ctx, tenantID, actor, c, claims.StatusRejected); err != nil {
					return err
				}
				res.Rejected++
			}
		}
		return s.record(ctx, tenantID, actor, claims.EventAcknowledgementRead, objBatch, "", guard.OutcomeAllowed)
	default:
		return ErrInvalid
	}
}

func (s *Service) applyRemit(ctx context.Context, tenantID string, actor authz.Actor, f clearinghouse.File, res *PollResult) error {
	payments, err := x835.Parse(f.Data)
	if err != nil {
		return ErrInvalid
	}
	for _, p := range payments {
		for _, cp := range p.Claims {
			c, found, err := s.d.Store.ClaimByControlNumber(ctx, tenantID, cp.PatientControlNumber)
			if err != nil {
				return ErrInternal
			}
			if !found {
				res.Unmatched++
				continue
			}
			if c.Status == claims.StatusSubmitted {
				// An 835 can arrive without a 277CA; payment implies acceptance.
				if err := s.settle(ctx, tenantID, actor, c, claims.StatusAccepted); err != nil {
					return err
				}
				c.Status = claims.StatusAccepted
			}
			id, err := s.d.NewID()
			if err != nil {
				return ErrInternal
			}
			r := cp.Remit.Clone()
			r.ID, r.TenantID, r.ClaimRef, r.ReceivedAt, r.Synthetic = id, tenantID, c.ID, s.now(), c.Synthetic
			if err := s.d.Store.InsertRemittance(ctx, r); err != nil {
				return storeErr(err)
			}
			if err := s.record(ctx, tenantID, actor, claims.EventRemittancePosted, objClaim, c.ID, guard.OutcomeAllowed); err != nil {
				return err
			}
			res.Remittances++
			if c.Status == claims.StatusAccepted {
				if err := s.settle(ctx, tenantID, actor, c, claims.ClaimStatusForRemit(r)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ListPayers returns the clinic's payers. Admin and billing.
func (s *Service) ListPayers(ctx context.Context, tenantID string, actor authz.Actor) ([]claims.Payer, error) {
	obj := authz.Object{Type: objPayer}
	if err := s.check(ctx, tenantID, actor, authz.ActionRead, obj, phiguard.P0, claimperm.ActionViewPayers, false, true); err != nil {
		return nil, err
	}
	out, err := s.d.Store.ListPayers(ctx, tenantID)
	if err != nil {
		return nil, ErrInternal
	}
	return out, nil
}

// EndCoverage sets the last day a client's coverage is active. The coverage
// must be the client's; the day must not be before its first day.
func (s *Service) EndCoverage(ctx context.Context, tenantID string, actor authz.Actor, clientRef, coverageID string, last time.Time) (claims.Coverage, error) {
	obj := authz.Object{Type: objCoverage, ID: coverageID, ClientRef: clientRef}
	if err := s.check(ctx, tenantID, actor, authz.ActionWrite, obj, phiguard.P1, claimperm.ActionManageCoverage, true, true); err != nil {
		return claims.Coverage{}, err
	}
	list, err := s.d.Store.ListCoverage(ctx, tenantID, clientRef)
	if err != nil {
		return claims.Coverage{}, ErrInternal
	}
	for _, c := range list {
		if c.ID != coverageID {
			continue
		}
		day := claims.DateOf(last)
		if day.Before(claims.DateOf(c.EffectiveFrom)) {
			return claims.Coverage{}, ErrInvalid
		}
		c.EffectiveTo = &day
		c.UpdatedAt = s.now()
		if err := s.d.Store.PutCoverage(ctx, c); err != nil {
			return claims.Coverage{}, storeErr(err)
		}
		if err := s.record(ctx, tenantID, actor, claims.EventCoverageSaved, objCoverage, c.ID, guard.OutcomeAllowed); err != nil {
			return claims.Coverage{}, err
		}
		return c, nil
	}
	return claims.Coverage{}, s.guard.NotFound(ctx, tenantID, actor, authz.Object{TenantID: tenantID, Type: objCoverage, ID: coverageID})
}

// Filing is the one question another module may ask the Claims module:
// whether claims will be filed for a client. The Good Faith Estimates module
// gets this, not the Service.
type Filing interface {
	ClaimsWillBeFiled(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (bool, error)
}

type filingOnly struct{ s *Service }

func (f filingOnly) ClaimsWillBeFiled(ctx context.Context, tenantID string, actor authz.Actor, clientID string) (bool, error) {
	return f.s.ClaimsWillBeFiled(ctx, tenantID, actor, clientID)
}

// Filing returns a value that answers ClaimsWillBeFiled and nothing else:
// a type assertion on it cannot reach the Service.
func (s *Service) Filing() Filing { return filingOnly{s} }

// partiesErr turns a Parties failure into the caller's error: not
// configured when the build supplies no parties, internal otherwise. Either
// way the attempt is audited and nothing is sent.
func (s *Service) partiesErr(ctx context.Context, tenantID string, actor authz.Actor, err error) error {
	_ = s.record(ctx, tenantID, actor, claims.EventClaimSubmitted, objBatch, "", guard.OutcomeError)
	if errors.Is(err, ErrPartiesUnavailable) {
		return ErrNotConfigured
	}
	return ErrInternal
}
