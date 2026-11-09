package guard

import (
	"context"
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/authz/pgpolicy"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	tenant      = "SYNTH-tenant-a"
	otherTenant = "SYNTH-tenant-b"
	objectID    = "SYNTH-object-a"
	actorUserID = "SYNTH-user-admin"
	objectType  = "client_record"

	sensitiveName  = "Riven SYNTH-Ashgrove"
	sensitiveEmail = "riven.ashgrove@example.invalid"
)

var _ Policies = (*pgpolicy.Source)(nil)

type fakeCareTeam struct {
	links map[[3]string]bool
}

func (ct fakeCareTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return ct.links[[3]string{tenantID, clinicianUserID, clientRef}]
}

type fakePolicies struct {
	careTeam authz.CareTeam
	switches switches.Set
	calls    map[string]int
	err      error
}

func newFakePolicies(ct authz.CareTeam, set switches.Set) *fakePolicies {
	return &fakePolicies{careTeam: ct, switches: set, calls: make(map[string]int)}
}

func (p *fakePolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	_ = ctx
	p.calls[tenantID]++
	if p.err != nil {
		return authz.Policy{}, p.err
	}
	return authz.Policy{
		Tenant:   switches.Tenant{ID: tenantID, Switches: p.switches},
		CareTeam: p.careTeam,
	}, nil
}

func (p *fakePolicies) total() int {
	n := 0
	for _, calls := range p.calls {
		n += calls
	}
	return n
}

func adminActor() authz.Actor {
	return authz.Actor{TenantID: tenant, UserID: actorUserID, Role: authz.RoleAdmin, MFAVerified: true}
}

func offTeamClinician() authz.Actor {
	return authz.Actor{TenantID: tenant, UserID: actorUserID, Role: authz.RoleClinician, MFAVerified: true}
}

func obj() authz.Object {
	return authz.Object{TenantID: tenant, Type: objectType, ID: objectID}
}

func newGuard(t *testing.T, store *audit.MemoryStore, pol *fakePolicies) *Guard {
	t.Helper()
	g, err := New(pol, audit.NewWriter(store), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return g
}

type failAuditStore struct{}

func (failAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	_ = ctx
	_ = tenantID
	return audit.Event{}, false, nil
}

func (failAuditStore) Append(ctx context.Context, e audit.Event) error {
	_ = ctx
	_ = e
	return errors.New("SYNTH audit down")
}

func (failAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	_ = ctx
	_ = tenantID
	return nil, nil
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	writer := audit.NewWriter(audit.NewMemoryStore())

	if _, err := New(nil, writer, "guard"); !errors.Is(err, ErrMissingDependency) {
		t.Errorf("New(nil policies) err = %v, want ErrMissingDependency", err)
	}
	if _, err := New(pol, nil, "guard"); !errors.Is(err, ErrMissingDependency) {
		t.Errorf("New(nil writer) err = %v, want ErrMissingDependency", err)
	}
	if g, err := New(pol, writer, "guard"); err != nil || g == nil {
		t.Fatalf("New(good dependencies) = %v, %v; want guard, nil", g, err)
	}
}

func TestCheckCrossTenantActorDoesNotLoadPolicy(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	a := authz.Actor{TenantID: otherTenant, UserID: actorUserID, Role: authz.RoleAdmin, MFAVerified: true}
	err := g.Check(ctx, tenant, a, authz.ActionRead, obj(), phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}
	if pol.total() != 0 {
		t.Errorf("Policy calls = %d, want 0 for a cross-tenant call", pol.total())
	}

	events, err := auditStore.All(ctx, otherTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events in actor's chain = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != OutcomeCrossTenant {
		t.Errorf("Outcome = %q, want %q", e.Outcome, OutcomeCrossTenant)
	}
	if e.Action != actionCrossTenant {
		t.Errorf("Action = %q, want %q", e.Action, actionCrossTenant)
	}
	if e.TenantID != otherTenant {
		t.Errorf("TenantID = %q, want the actor's own tenant %q", e.TenantID, otherTenant)
	}
	if e.ActorUserID != actorUserID {
		t.Errorf("ActorUserID = %q, want %q", e.ActorUserID, actorUserID)
	}
	if e.ObjectType != objectType || e.ObjectID != objectID || e.Source != "guard" {
		t.Errorf("ObjectType/ObjectID/Source = %q/%q/%q", e.ObjectType, e.ObjectID, e.Source)
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestCheckCrossTenantObjectDoesNotLoadPolicy(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	o := authz.Object{TenantID: otherTenant, Type: objectType, ID: objectID}
	err := g.Check(ctx, tenant, adminActor(), authz.ActionWrite, o, phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}
	if pol.total() != 0 {
		t.Errorf("Policy calls = %d, want 0 for a cross-tenant object", pol.total())
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Outcome != OutcomeCrossTenant {
		t.Errorf("Outcome = %q, want %q", events[0].Outcome, OutcomeCrossTenant)
	}
}

func TestCheckPolicyLoadErrorAuditsError(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	pol.err = errors.New("SYNTH policy source down")
	g := newGuard(t, auditStore, pol)

	err := g.Check(ctx, tenant, adminActor(), authz.ActionWrite, obj(), phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != OutcomeError {
		t.Errorf("Outcome = %q, want %q", e.Outcome, OutcomeError)
	}
	if e.Action != actionError {
		t.Errorf("Action = %q, want %q", e.Action, actionError)
	}
	if e.TenantID != tenant || e.ActorUserID != actorUserID || e.ObjectType != objectType || e.ObjectID != objectID || e.Source != "guard" {
		t.Errorf("event fields = %q/%q/%q/%q/%q", e.TenantID, e.ActorUserID, e.ObjectType, e.ObjectID, e.Source)
	}
}

func TestCheckAllowedAuditsAllowed(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	err := g.Check(ctx, tenant, adminActor(), authz.ActionWrite, obj(), phiguard.P1, CheckOptions{})
	if err != nil {
		t.Fatalf("Check allowed: %v", err)
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != OutcomeAllowed {
		t.Errorf("Outcome = %q, want %q", e.Outcome, OutcomeAllowed)
	}
	if e.Action != authz.AuditAllow {
		t.Errorf("Action = %q, want %q", e.Action, authz.AuditAllow)
	}
	if e.TenantID != tenant || e.ActorUserID != actorUserID || e.ObjectType != objectType || e.ObjectID != objectID || e.Source != "guard" {
		t.Errorf("event fields = %q/%q/%q/%q/%q", e.TenantID, e.ActorUserID, e.ObjectType, e.ObjectID, e.Source)
	}
}

func TestCheckAllowedReadWithoutAuditWritesNothing(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Set{AuditReads: switches.Lower})
	g := newGuard(t, auditStore, pol)

	err := g.Check(ctx, tenant, adminActor(), authz.ActionRead, obj(), phiguard.P0, CheckOptions{})
	if err != nil {
		t.Fatalf("Check allowed read: %v", err)
	}
	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("audit events = %d, want 0 when Decision.Audit is false", len(events))
	}
}

func TestCheckDeniedVisibleReturnsForbidden(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	err := g.Check(ctx, tenant, offTeamClinician(), authz.ActionRead, obj(), phiguard.P1, CheckOptions{Hidden: false})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrForbidden {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrForbidden)
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Outcome != OutcomeDenied {
		t.Errorf("Outcome = %q, want %q", events[0].Outcome, OutcomeDenied)
	}
	if events[0].Action != authz.AuditDeny {
		t.Errorf("Action = %q, want %q", events[0].Action, authz.AuditDeny)
	}
}

func TestCheckDeniedHiddenReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	err := g.Check(ctx, tenant, offTeamClinician(), authz.ActionRead, obj(), phiguard.P1, CheckOptions{Hidden: true})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Outcome != OutcomeDenied {
		t.Errorf("Outcome = %q, want %q", events[0].Outcome, OutcomeDenied)
	}
	if events[0].Action != authz.AuditDeny {
		t.Errorf("Action = %q, want %q", events[0].Action, authz.AuditDeny)
	}
}

func TestCheckAllowedAuditFailureReturnsInternal(t *testing.T) {
	ctx := context.Background()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g, err := New(pol, audit.NewWriter(failAuditStore{}), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	err = g.Check(ctx, tenant, adminActor(), authz.ActionWrite, obj(), phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
	}
}

func TestCheckDeniedAuditFailureReturnsRefusalError(t *testing.T) {
	ctx := context.Background()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())

	visible, err := New(pol, audit.NewWriter(failAuditStore{}), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = visible.Check(ctx, tenant, offTeamClinician(), authz.ActionRead, obj(), phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrForbidden {
		t.Errorf("visible refusal code = %q, want %q", code, phiguard.ErrForbidden)
	}

	hidden, err := New(pol, audit.NewWriter(failAuditStore{}), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = hidden.Check(ctx, tenant, offTeamClinician(), authz.ActionRead, obj(), phiguard.P1, CheckOptions{Hidden: true})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("hidden refusal code = %q, want %q", code, phiguard.ErrNotFound)
	}
}

func TestCheckCrossTenantAuditFailureReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g, err := New(pol, audit.NewWriter(failAuditStore{}), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	a := authz.Actor{TenantID: otherTenant, UserID: actorUserID, Role: authz.RoleAdmin, MFAVerified: true}
	err = g.Check(ctx, tenant, a, authz.ActionRead, obj(), phiguard.P1, CheckOptions{})
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}
}

func TestNotFoundAuditsNotFound(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	err := g.NotFound(ctx, tenant, adminActor(), obj())
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != OutcomeNotFound {
		t.Errorf("Outcome = %q, want %q", e.Outcome, OutcomeNotFound)
	}
	if e.Action != actionNotFound {
		t.Errorf("Action = %q, want %q", e.Action, actionNotFound)
	}
	if e.TenantID != tenant || e.ActorUserID != actorUserID || e.ObjectType != objectType || e.ObjectID != objectID || e.Source != "guard" {
		t.Errorf("event fields = %q/%q/%q/%q/%q", e.TenantID, e.ActorUserID, e.ObjectType, e.ObjectID, e.Source)
	}
}

func TestNotFoundAuditFailureReturnsNotFound(t *testing.T) {
	ctx := context.Background()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g, err := New(pol, audit.NewWriter(failAuditStore{}), "guard")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	err = g.NotFound(ctx, tenant, adminActor(), obj())
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrNotFound {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrNotFound)
	}
}

func TestAuditEventFieldsAreIdsAndLabelsOnly(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	pol := newFakePolicies(fakeCareTeam{links: map[[3]string]bool{}}, switches.Defaults())
	g := newGuard(t, auditStore, pol)

	_ = g.Check(ctx, tenant, adminActor(), authz.ActionWrite, obj(), phiguard.P1, CheckOptions{})
	_ = g.Check(ctx, tenant, offTeamClinician(), authz.ActionRead, obj(), phiguard.P1, CheckOptions{Hidden: true})
	_ = g.NotFound(ctx, tenant, adminActor(), obj())

	crossActor := authz.Actor{TenantID: otherTenant, UserID: actorUserID, Role: authz.RoleAdmin, MFAVerified: true}
	_ = g.Check(ctx, tenant, crossActor, authz.ActionRead, obj(), phiguard.P1, CheckOptions{})

	objectMismatch := authz.Object{TenantID: otherTenant, Type: objectType, ID: objectID}
	_ = g.Check(ctx, tenant, adminActor(), authz.ActionWrite, objectMismatch, phiguard.P1, CheckOptions{})

	events := make([]audit.Event, 0)
	for _, tID := range []string{tenant, otherTenant} {
		got, err := auditStore.All(ctx, tID)
		if err != nil {
			t.Fatalf("audit All(%q): %v", tID, err)
		}
		events = append(events, got...)
	}
	if len(events) != 5 {
		t.Fatalf("audit events = %d, want 5", len(events))
	}

	actions := map[string]bool{
		authz.AuditAllow:  true,
		authz.AuditDeny:   true,
		actionCrossTenant: true,
		actionNotFound:    true,
	}
	outcomes := map[string]bool{
		OutcomeAllowed:     true,
		OutcomeDenied:      true,
		OutcomeNotFound:    true,
		OutcomeCrossTenant: true,
	}

	for _, e := range events {
		fields := map[string]string{
			"TenantID":    e.TenantID,
			"ActorUserID": e.ActorUserID,
			"Action":      e.Action,
			"ObjectType":  e.ObjectType,
			"ObjectID":    e.ObjectID,
			"Outcome":     e.Outcome,
			"Source":      e.Source,
		}
		for name, val := range fields {
			if strings.Contains(val, sensitiveName) || strings.Contains(val, sensitiveEmail) {
				t.Errorf("event field %s holds sensitive value %q", name, val)
			}
		}
		if !actions[e.Action] {
			t.Errorf("Action = %q, want an id/label", e.Action)
		}
		if !outcomes[e.Outcome] {
			t.Errorf("Outcome = %q, want an id/label", e.Outcome)
		}
		if e.TenantID != tenant && e.TenantID != otherTenant {
			t.Errorf("TenantID = %q, want a tenant id", e.TenantID)
		}
		if e.ActorUserID != actorUserID {
			t.Errorf("ActorUserID = %q, want %q", e.ActorUserID, actorUserID)
		}
		if e.ObjectType != objectType || e.ObjectID != objectID || e.Source != "guard" {
			t.Errorf("ObjectType/ObjectID/Source = %q/%q/%q", e.ObjectType, e.ObjectID, e.Source)
		}
	}

	for _, tID := range []string{tenant, otherTenant} {
		got, err := auditStore.All(ctx, tID)
		if err != nil {
			t.Fatalf("audit All(%q): %v", tID, err)
		}
		if ok, bad := audit.Verify(got); !ok {
			t.Errorf("audit.Verify(%q): not ok at index %d", tID, bad)
		}
	}
}
