package clientsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Fixed synthetic ids. None contains another's text, so the no-PHI audit test
// can prove a sensitive value is absent without a substring collision.
const (
	tenant        = "SYNTH-tenant-a"
	otherTenant   = "SYNTH-tenant-b"
	clientAID     = "SYNTH-client-a"
	clientEmptyID = "SYNTH-client-pref-empty"
	missingID     = "SYNTH-client-missing"

	adminUser     = "SYNTH-user-admin"
	frontDeskUser = "SYNTH-user-front"
	clinOnUser    = "SYNTH-user-clin-on"
	clinOffUser   = "SYNTH-user-clin-off"
	unknownUser   = "SYNTH-user-unknown"
	mfalessUser   = "SYNTH-user-mfaless"
	outsiderUser  = "SYNTH-user-outsider"

	clinLinked    = "SYNTH-clin-linked"
	clinUnrelated = "SYNTH-clin-unrelated"

	// Sensitive values, kept out of the audit chain.
	legalName   = "Riven SYNTH-Ashgrove"
	prefName    = "Riven"
	clientEmail = "riven.ashgrove@example.invalid"
	clientPhone = "+1-555-0142"
)

func testClient() clientrecord.Client {
	return clientrecord.Client{
		ID:            clientAID,
		TenantID:      tenant,
		LegalName:     legalName,
		PreferredName: prefName,
		Email:         clientEmail,
		Phone:         clientPhone,
		ContactPrefs: clientrecord.ContactPrefs{
			Channels: []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS},
		},
		Status:    clientapi.StatusActive,
		Synthetic: true,
	}
}

// fakeCareTeam answers OnCareTeam from a fixed set of links.
type fakeCareTeam struct {
	links map[[3]string]bool
}

func (ct fakeCareTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return ct.links[[3]string{tenantID, clinicianUserID, clientRef}]
}

// fakePolicies returns a default-switches tenant policy for any tenant over a
// fixed care-team source.
type fakePolicies struct {
	careTeam authz.CareTeam
}

func (p fakePolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	_ = ctx
	return authz.Policy{
		Tenant:   switches.Tenant{ID: tenantID, Switches: switches.Defaults()},
		CareTeam: p.careTeam,
	}, nil
}

func newTestService(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	ct := fakeCareTeam{links: map[[3]string]bool{
		{tenant, clinOnUser, clientAID}: true,
		{tenant, clinLinked, clientAID}: true,
	}}
	store := NewMemoryStore()
	if err := store.Put(testClient()); err != nil {
		t.Fatalf("Put test client: %v", err)
	}
	emptyPref := testClient()
	emptyPref.ID = clientEmptyID
	emptyPref.PreferredName = ""
	if err := store.Put(emptyPref); err != nil {
		t.Fatalf("Put empty-preferred client: %v", err)
	}
	auditStore := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{careTeam: ct}, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, store, auditStore
}

func actor(role authz.Role, userID string) authz.Actor {
	return authz.Actor{TenantID: tenant, UserID: userID, Role: role, MFAVerified: true}
}

// failAuditStore is an audit.Store whose Append always fails, to exercise the
// fail-closed audit path. Last succeeds so the Writer reaches Append.
type failAuditStore struct{}

func (failAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	_ = ctx
	_ = tenantID
	return audit.Event{}, false, nil
}

func (failAuditStore) Append(ctx context.Context, e audit.Event) error {
	_ = ctx
	_ = e
	return errors.New("audit down")
}

func (failAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	_ = ctx
	_ = tenantID
	return nil, nil
}

func TestServiceImplementsReader(t *testing.T) {
	var _ clientapi.Reader = (*Service)(nil)
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	ct := fakeCareTeam{links: map[[3]string]bool{}}
	store := NewMemoryStore()
	pol := fakePolicies{careTeam: ct}
	writer := audit.NewWriter(audit.NewMemoryStore())

	if _, err := New(nil, pol, writer); !errors.Is(err, ErrMissingDependency) {
		t.Errorf("New(nil store) err = %v, want ErrMissingDependency", err)
	}
	if _, err := New(store, nil, writer); !errors.Is(err, ErrMissingDependency) {
		t.Errorf("New(nil policies) err = %v, want ErrMissingDependency", err)
	}
	if _, err := New(store, pol, nil); !errors.Is(err, ErrMissingDependency) {
		t.Errorf("New(nil writer) err = %v, want ErrMissingDependency", err)
	}
	svc, err := New(store, pol, writer)
	if err != nil || svc == nil {
		t.Fatalf("New(good deps) = %v, %v; want service, nil", svc, err)
	}
}

func TestMemoryStoreRejectsNonSynthetic(t *testing.T) {
	m := NewMemoryStore()
	c := testClient()
	c.Synthetic = false
	if err := m.Put(c); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("Put(non-synthetic) err = %v, want ErrNotSynthetic", err)
	}
	if _, found, err := m.Get(context.Background(), tenant, clientAID); found || err != nil {
		t.Fatalf("Get after refused Put = found %v, err %v; want false, nil", found, err)
	}
}

func TestMemoryStoreConcurrentUse(t *testing.T) {
	m := NewMemoryStore()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := m.Put(testClient()); err != nil {
				t.Errorf("concurrent Put: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, _, err := m.Get(context.Background(), tenant, clientAID); err != nil {
				t.Errorf("concurrent Get: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestGetClientSummaryAllowedRoles(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	cases := []struct {
		name  string
		actor authz.Actor
	}{
		{"admin", actor(authz.RoleAdmin, adminUser)},
		{"front_desk", actor(authz.RoleFrontDesk, frontDeskUser)},
		{"clinician_on_team", actor(authz.RoleClinician, clinOnUser)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.GetClientSummary(ctx, tenant, tc.actor, clientAID)
			if err != nil {
				t.Fatalf("GetClientSummary: %v", err)
			}
			if got.ID != clientAID {
				t.Errorf("ID = %q, want %q", got.ID, clientAID)
			}
			if got.DisplayName != prefName {
				t.Errorf("DisplayName = %q, want preferred %q", got.DisplayName, prefName)
			}
			if got.Status != clientapi.StatusActive {
				t.Errorf("Status = %q, want %q", got.Status, clientapi.StatusActive)
			}
		})
	}
}

func TestDisplayNameFallsBackToLegalName(t *testing.T) {
	svc, _, _ := newTestService(t)
	got, err := svc.GetClientSummary(context.Background(), tenant, actor(authz.RoleAdmin, adminUser), clientEmptyID)
	if err != nil {
		t.Fatalf("GetClientSummary: %v", err)
	}
	if got.DisplayName != legalName {
		t.Errorf("DisplayName = %q, want legal %q", got.DisplayName, legalName)
	}
}

func TestGetClientSummaryDenied(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	mfaless := actor(authz.RoleAdmin, mfalessUser)
	mfaless.MFAVerified = false
	disabled := actor(authz.RoleAdmin, adminUser)
	disabled.Disabled = true

	cases := []struct {
		name  string
		actor authz.Actor
	}{
		{"unassigned_clinician", actor(authz.RoleClinician, clinOffUser)},
		{"unknown_role", actor(authz.Role("volunteer"), unknownUser)},
		{"disabled_actor", disabled},
		{"no_mfa", mfaless},
		{"other_tenant_actor", authz.Actor{TenantID: otherTenant, UserID: outsiderUser, Role: authz.RoleAdmin, MFAVerified: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.GetClientSummary(ctx, tenant, tc.actor, clientAID); !errors.Is(err, clientapi.ErrNotFound) {
				t.Errorf("GetClientSummary err = %v, want clientapi.ErrNotFound", err)
			}
		})
	}
}

func TestOtherTenantActorUsesOtherTenantID(t *testing.T) {
	svc, _, _ := newTestService(t)
	outider := authz.Actor{TenantID: otherTenant, UserID: outsiderUser, Role: authz.RoleAdmin, MFAVerified: true}
	if _, err := svc.GetClientSummary(context.Background(), tenant, outider, clientAID); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("cross-tenant read err = %v, want ErrNotFound", err)
	}
}

func TestMissingAndDeniedShareOneError(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	// Missing: an admin who may read, but the client is not there.
	_, missErr := svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), missingID)
	// Denied: the client exists, but an unassigned clinician may not read it.
	_, denyErr := svc.GetClientSummary(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clientAID)

	for _, err := range []error{missErr, denyErr} {
		if !errors.Is(err, clientapi.ErrNotFound) {
			t.Errorf("err = %v, want errors.Is ErrNotFound", err)
		}
	}
	if missErr.Error() != denyErr.Error() {
		t.Errorf("missing text %q != denied text %q", missErr.Error(), denyErr.Error())
	}
}

// expectedOutcomes covers every call listed in the work order and the audit
// outcome each must leave. Every event is expected in the actor's own chain,
// which is the only chain a call may write into.
func TestAuditOutcomePerCall(t *testing.T) {
	ctx := context.Background()
	type call struct {
		name     string
		actor    authz.Actor
		clientID string
		outcome  string
	}
	mfaless := actor(authz.RoleAdmin, mfalessUser)
	mfaless.MFAVerified = false
	disabled := actor(authz.RoleAdmin, adminUser)
	disabled.Disabled = true

	calls := []call{
		{"admin_allowed", actor(authz.RoleAdmin, adminUser), clientAID, "allowed"},
		{"front_desk_allowed", actor(authz.RoleFrontDesk, frontDeskUser), clientAID, "allowed"},
		{"clinician_on_team_allowed", actor(authz.RoleClinician, clinOnUser), clientAID, "allowed"},
		{"clinician_off_team_denied", actor(authz.RoleClinician, clinOffUser), clientAID, "denied"},
		{"unknown_role_denied", actor(authz.Role("volunteer"), unknownUser), clientAID, "denied"},
		{"disabled_denied", disabled, clientAID, "denied"},
		{"no_mfa_denied", mfaless, clientAID, "denied"},
		{"other_tenant_cross_tenant_denied", authz.Actor{TenantID: otherTenant, UserID: outsiderUser, Role: authz.RoleAdmin, MFAVerified: true}, clientAID, "cross_tenant_denied"},
		{"missing_not_found", actor(authz.RoleAdmin, adminUser), missingID, "not_found"},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			svc, _, auditStore := newTestService(t)
			_, _ = svc.GetClientSummary(ctx, tenant, c.actor, c.clientID)

			events, err := auditStore.All(ctx, c.actor.TenantID)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			e := events[0]
			if e.Outcome != c.outcome {
				t.Errorf("Outcome = %q, want %q", e.Outcome, c.outcome)
			}
			if e.Action != "client_record.read" {
				t.Errorf("Action = %q", e.Action)
			}
			if e.ObjectType != "client_record" {
				t.Errorf("ObjectType = %q", e.ObjectType)
			}
			if e.ObjectID != c.clientID {
				t.Errorf("ObjectID = %q, want %q", e.ObjectID, c.clientID)
			}
			if e.Source != "clientsvc" {
				t.Errorf("Source = %q, want clientsvc", e.Source)
			}
			if e.TenantID != c.actor.TenantID {
				t.Errorf("TenantID = %q, want the actor's own tenant %q", e.TenantID, c.actor.TenantID)
			}
			if e.ActorUserID != c.actor.UserID {
				t.Errorf("ActorUserID = %q, want %q", e.ActorUserID, c.actor.UserID)
			}
			if ok, bad := audit.Verify(events); !ok {
				t.Errorf("audit.Verify: not ok at index %d", bad)
			}
		})
	}
}

func TestAuditChainVerifiesAcrossCalls(t *testing.T) {
	svc, _, auditStore := newTestService(t)
	ctx := context.Background()
	_, _ = svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	_, _ = svc.GetClientSummary(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clientAID)
	_, _ = svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), missingID)

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("audit events = %d, want 3", len(events))
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestAuditCarriesNoPHI(t *testing.T) {
	svc, _, auditStore := newTestService(t)
	ctx := context.Background()

	_, _ = svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	_, _ = svc.GetClientSummary(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clientAID)
	_, _ = svc.ReminderChannels(ctx, tenant, actor(authz.RoleFrontDesk, frontDeskUser), clientAID)
	_, _ = svc.IsOnCareTeam(ctx, tenant, actor(authz.RoleAdmin, adminUser), clinLinked, clientAID)

	events, err := auditStore.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("no audit events written")
	}
	sensitive := []string{legalName, prefName, clientEmail, clientPhone}
	for _, e := range events {
		fields := map[string]string{
			"TenantID":    e.TenantID,
			"ActorUserID": e.ActorUserID,
			"Action":      e.Action,
			"ObjectType":  e.ObjectType,
			"ObjectID":    e.ObjectID,
			"Outcome":     e.Outcome,
			"Source":      e.Source,
			"PrevHash":    e.PrevHash,
			"Hash":        e.Hash,
		}
		for name, val := range fields {
			for _, s := range sensitive {
				if strings.Contains(val, s) {
					t.Errorf("event field %s (%q) contains sensitive value %q", name, val, s)
				}
			}
		}
	}
}

func TestAuditWriteFailureFailsClosed(t *testing.T) {
	ct := fakeCareTeam{links: map[[3]string]bool{{tenant, clinOnUser, clientAID}: true}}
	store := NewMemoryStore()
	if err := store.Put(testClient()); err != nil {
		t.Fatalf("Put: %v", err)
	}
	svc, err := New(store, fakePolicies{careTeam: ct}, audit.NewWriter(failAuditStore{}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := svc.GetClientSummary(context.Background(), tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if err == nil {
		t.Fatal("GetClientSummary over failing audit store: want error, got nil")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
	}
	if got != (clientapi.ClientSummary{}) {
		t.Errorf("summary = %+v, want zero", got)
	}
}

func TestIsOnCareTeam(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	admin := actor(authz.RoleAdmin, adminUser)

	on, err := svc.IsOnCareTeam(ctx, tenant, admin, clinLinked, clientAID)
	if err != nil {
		t.Fatalf("IsOnCareTeam linked: %v", err)
	}
	if !on {
		t.Error("IsOnCareTeam(linked) = false, want true")
	}
	off, err := svc.IsOnCareTeam(ctx, tenant, admin, clinUnrelated, clientAID)
	if err != nil {
		t.Fatalf("IsOnCareTeam unrelated: %v", err)
	}
	if off {
		t.Error("IsOnCareTeam(unrelated) = true, want false")
	}
}

func TestIsOnCareTeamDeniedActor(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	// The actor may not see the client, so the care-team answer is refused.
	_, err := svc.IsOnCareTeam(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clinLinked, clientAID)
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("IsOnCareTeam denied actor err = %v, want ErrNotFound", err)
	}
}

func TestReminderChannelsReturnsACopy(t *testing.T) {
	svc, store, _ := newTestService(t)
	ctx := context.Background()

	got, err := svc.ReminderChannels(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if err != nil {
		t.Fatalf("ReminderChannels: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("channels = %v, want two", got)
	}
	got[0] = "tampered"
	again, err := svc.ReminderChannels(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if err != nil {
		t.Fatalf("ReminderChannels second call: %v", err)
	}
	if again[0] == "tampered" {
		t.Error("mutating the returned slice changed the store")
	}
	// The store's own copy is intact too.
	stored, _, _ := store.Get(ctx, tenant, clientAID)
	if stored.ContactPrefs.Channels[0] == "tampered" {
		t.Error("mutating the returned slice changed the stored client")
	}
}

func TestReminderChannelsEmptyForNone(t *testing.T) {
	svc, store, _ := newTestService(t)
	ctx := context.Background()
	c := testClient()
	c.ID = "SYNTH-client-nachannels"
	c.ContactPrefs.Channels = nil
	if err := store.Put(c); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := svc.ReminderChannels(ctx, tenant, actor(authz.RoleAdmin, adminUser), c.ID)
	if err != nil {
		t.Fatalf("ReminderChannels: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("channels = %v, want empty", got)
	}
}

func TestDeniedClientIsNeverLoaded(t *testing.T) {
	// A store that fails the read proves the decision runs first: a denied
	// actor must not reach the Store, so the injected read error never surfaces.
	tracker := &erroringStore{}
	svc, err := New(tracker, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}, audit.NewWriter(audit.NewMemoryStore()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = svc.GetClientSummary(context.Background(), tenant, actor(authz.RoleClinician, clinOffUser), clientAID)
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("denied read err = %v, want ErrNotFound", err)
	}
	if tracker.calls != 0 {
		t.Errorf("Store.Get calls = %d, want 0 for a denied actor", tracker.calls)
	}
}

// erroringStore fails every Get, to confirm the decision runs before the read.
type erroringStore struct {
	calls int
}

func (s *erroringStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	s.calls++
	return clientrecord.Client{}, false, errors.New("store must not be reached")
}

// spyAuditStore is an audit.Store that remembers every event appended to every
// chain, so a test can see what was written anywhere and not only inside one
// tenant's chain. Append fails while fail is set, to exercise a failing audit.
type spyAuditStore struct {
	mu       sync.Mutex
	chains   map[string][]audit.Event
	appended []audit.Event
	fail     bool
}

func newSpyAuditStore() *spyAuditStore {
	return &spyAuditStore{chains: make(map[string][]audit.Event)}
}

func (s *spyAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	chain := s.chains[tenantID]
	if len(chain) == 0 {
		return audit.Event{}, false, nil
	}
	return chain[len(chain)-1], true, nil
}

func (s *spyAuditStore) Append(ctx context.Context, e audit.Event) error {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("SYNTH audit down")
	}
	s.chains[e.TenantID] = append(s.chains[e.TenantID], e)
	s.appended = append(s.appended, e)
	return nil
}

func (s *spyAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	chain := s.chains[tenantID]
	out := make([]audit.Event, len(chain))
	copy(out, chain)
	return out, nil
}

// written returns every appended event, in the order it was appended.
func (s *spyAuditStore) written() []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]audit.Event, len(s.appended))
	copy(out, s.appended)
	return out
}

// tenants returns the id of every tenant with at least one event, sorted.
func (s *spyAuditStore) tenants() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.chains))
	for tenantID := range s.chains {
		out = append(out, tenantID)
	}
	slices.Sort(out)
	return out
}

// verifyEveryChain walks every chain the spy holds and refuses a broken link or
// an event that belongs to no tenant: no chain of an empty tenant id, and no
// event anywhere with an empty TenantID.
func verifyEveryChain(t *testing.T, spy *spyAuditStore) {
	t.Helper()
	ctx := context.Background()
	for _, e := range spy.written() {
		if e.TenantID == "" {
			t.Errorf("event with outcome %q carries an empty TenantID", e.Outcome)
		}
	}
	for _, tenantID := range spy.tenants() {
		if tenantID == "" {
			t.Error("an event was written into the chain of an empty tenant id")
		}
		events, err := spy.All(ctx, tenantID)
		if err != nil {
			t.Fatalf("audit All(%q): %v", tenantID, err)
		}
		if ok, bad := audit.Verify(events); !ok {
			t.Errorf("audit.Verify of chain %q: not ok at index %d", tenantID, bad)
		}
	}
}

// countingPolicies is a Policies that counts the tenants it is asked about and
// fails every call while err is set.
type countingPolicies struct {
	careTeam authz.CareTeam
	calls    map[string]int
	err      error
}

func newCountingPolicies(careTeam authz.CareTeam) *countingPolicies {
	return &countingPolicies{careTeam: careTeam, calls: make(map[string]int)}
}

func (p *countingPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	_ = ctx
	p.calls[tenantID]++
	if p.err != nil {
		return authz.Policy{}, p.err
	}
	return authz.Policy{
		Tenant:   switches.Tenant{ID: tenantID, Switches: switches.Defaults()},
		CareTeam: p.careTeam,
	}, nil
}

// total returns how many times Policy was called for any tenant.
func (p *countingPolicies) total() int {
	n := 0
	for _, calls := range p.calls {
		n += calls
	}
	return n
}

// countingStore is a Store that counts the tenants it is asked to read and
// fails every read while err is set.
type countingStore struct {
	calls map[string]int
	err   error
}

func newCountingStore() *countingStore {
	return &countingStore{calls: make(map[string]int)}
}

func (s *countingStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	_ = clientID
	s.calls[tenantID]++
	if s.err != nil {
		return clientrecord.Client{}, false, s.err
	}
	return clientrecord.Client{}, false, nil
}

// total returns how many times Get was called for any tenant.
func (s *countingStore) total() int {
	n := 0
	for _, calls := range s.calls {
		n += calls
	}
	return n
}

// newSpyService returns a Service over a counting Store, counting Policies and
// a spy audit store, so a test can see which tenants were reached and which
// chains were written.
func newSpyService(t *testing.T) (*Service, *countingStore, *countingPolicies, *spyAuditStore) {
	t.Helper()
	store := newCountingStore()
	pol := newCountingPolicies(fakeCareTeam{links: map[[3]string]bool{}})
	spy := newSpyAuditStore()
	svc, err := New(store, pol, audit.NewWriter(spy))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, store, pol, spy
}

func TestActorWithoutTenantWritesNoAudit(t *testing.T) {
	ctx := context.Background()
	// An actor with no tenant of its own has no chain of its own; the rules
	// forbid writing an event with an empty TenantID into any chain.
	ghost := authz.Actor{UserID: adminUser, Role: authz.RoleAdmin, MFAVerified: true}
	for _, asked := range []string{tenant, ""} {
		svc, store, pol, spy := newSpyService(t)
		got, err := svc.GetClientSummary(ctx, asked, ghost, clientAID)
		if !errors.Is(err, clientapi.ErrNotFound) {
			t.Errorf("tenant %q: err = %v, want clientapi.ErrNotFound", asked, err)
		}
		if got != (clientapi.ClientSummary{}) {
			t.Errorf("tenant %q: summary = %+v, want zero", asked, got)
		}
		if events := spy.written(); len(events) != 0 {
			t.Errorf("tenant %q: audit events written = %d, want none: %+v", asked, len(events), events)
		}
		if chains := spy.tenants(); len(chains) != 0 {
			t.Errorf("tenant %q: chains written = %v, want none", asked, chains)
		}
		if pol.total() != 0 || store.total() != 0 {
			t.Errorf("tenant %q: Policy calls = %d, Store calls = %d, want none", asked, pol.total(), store.total())
		}
		verifyEveryChain(t, spy)
	}
}

func TestCrossTenantDeniedAuditsActorChainOnly(t *testing.T) {
	ctx := context.Background()
	svc, store, pol, spy := newSpyService(t)
	a := actor(authz.RoleAdmin, adminUser)

	got, err := svc.GetClientSummary(ctx, otherTenant, a, clientAID)
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("cross-tenant err = %v, want clientapi.ErrNotFound", err)
	}
	if got != (clientapi.ClientSummary{}) {
		t.Errorf("summary = %+v, want zero", got)
	}

	events, err := spy.All(ctx, tenant)
	if err != nil {
		t.Fatalf("audit All(actor tenant): %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events in the actor's chain = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != "cross_tenant_denied" {
		t.Errorf("Outcome = %q, want cross_tenant_denied", e.Outcome)
	}
	if e.TenantID != tenant {
		t.Errorf("TenantID = %q, want the actor's own tenant %q", e.TenantID, tenant)
	}
	if e.ActorUserID != adminUser {
		t.Errorf("ActorUserID = %q, want %q", e.ActorUserID, adminUser)
	}
	if e.ObjectID != clientAID {
		t.Errorf("ObjectID = %q, want %q", e.ObjectID, clientAID)
	}
	if e.Action != "client_record.read" || e.ObjectType != "client_record" || e.Source != "clientsvc" {
		t.Errorf("Action/ObjectType/Source = %q/%q/%q, want client_record.read/client_record/clientsvc",
			e.Action, e.ObjectType, e.Source)
	}

	// The requested tenant's chain is never written, and its Policy and Store
	// are never reached: no tenant but the actor's own is touched at all.
	other, err := spy.All(ctx, otherTenant)
	if err != nil {
		t.Fatalf("audit All(requested tenant): %v", err)
	}
	if len(other) != 0 {
		t.Errorf("audit events in the requested tenant's chain = %d, want none", len(other))
	}
	if pol.calls[otherTenant] != 0 || store.calls[otherTenant] != 0 {
		t.Errorf("requested tenant: Policy calls = %d, Store calls = %d, want none",
			pol.calls[otherTenant], store.calls[otherTenant])
	}
	if pol.total() != 0 || store.total() != 0 {
		t.Errorf("Policy calls = %d, Store calls = %d, want none for a cross-tenant call",
			pol.total(), store.total())
	}
	if written := spy.written(); len(written) != 1 {
		t.Errorf("audit events written anywhere = %d, want 1", len(written))
	}
	verifyEveryChain(t, spy)
}

func TestEmptyTenantIDAuditsActorChain(t *testing.T) {
	ctx := context.Background()
	a := actor(authz.RoleAdmin, adminUser)

	cases := []struct {
		name string
		call func(svc *Service) error
	}{
		{"get_client_summary", func(svc *Service) error {
			_, err := svc.GetClientSummary(ctx, "", a, clientAID)
			return err
		}},
		{"reminder_channels", func(svc *Service) error {
			_, err := svc.ReminderChannels(ctx, "", a, clientAID)
			return err
		}},
		{"is_on_care_team", func(svc *Service) error {
			_, err := svc.IsOnCareTeam(ctx, "", a, clinLinked, clientAID)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := newSpyService(t)
			if err := tc.call(svc); !errors.Is(err, clientapi.ErrNotFound) {
				t.Fatalf("err = %v, want clientapi.ErrNotFound", err)
			}
			events, err := spy.All(ctx, tenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events in the actor's chain = %d, want 1", len(events))
			}
			if events[0].Outcome != "cross_tenant_denied" {
				t.Errorf("Outcome = %q, want cross_tenant_denied", events[0].Outcome)
			}
			if events[0].TenantID != tenant {
				t.Errorf("TenantID = %q, want the actor's own tenant %q", events[0].TenantID, tenant)
			}
			if events[0].ObjectID != clientAID {
				t.Errorf("ObjectID = %q, want %q", events[0].ObjectID, clientAID)
			}
			if pol.total() != 0 || store.total() != 0 {
				t.Errorf("Policy calls = %d, Store calls = %d, want none for an empty tenant id",
					pol.total(), store.total())
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestDependencyFailureAuditsErrorOutcome(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		policyOK bool
	}{
		{"policies_error", false},
		{"store_error", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := newSpyService(t)
			if !tc.policyOK {
				pol.err = errors.New("SYNTH policy source down")
			} else {
				store.err = errors.New("SYNTH store down")
			}

			got, err := svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
			if err == nil {
				t.Fatal("err = nil, want the internal-code error")
			}
			if errors.Is(err, clientapi.ErrNotFound) {
				t.Errorf("err = %v, want the internal-code error, not ErrNotFound", err)
			}
			if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
				t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
			}
			if got != (clientapi.ClientSummary{}) {
				t.Errorf("summary = %+v, want zero", got)
			}

			events, err := spy.All(ctx, tenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events in the tenant's chain = %d, want 1", len(events))
			}
			e := events[0]
			if e.Outcome != "error" {
				t.Errorf("Outcome = %q, want error", e.Outcome)
			}
			if e.TenantID != tenant {
				t.Errorf("TenantID = %q, want %q", e.TenantID, tenant)
			}
			if e.ObjectID != clientAID {
				t.Errorf("ObjectID = %q, want %q", e.ObjectID, clientAID)
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestDependencyFailureAndFailedAuditStillFailClosed(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		policyOK bool
	}{
		{"policies_error", false},
		{"store_error", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := newSpyService(t)
			spy.fail = true
			if !tc.policyOK {
				pol.err = errors.New("SYNTH policy source down")
			} else {
				store.err = errors.New("SYNTH store down")
			}

			got, err := svc.GetClientSummary(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
			if err == nil {
				t.Fatal("err = nil, want the internal-code error")
			}
			if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
				t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
			}
			if got != (clientapi.ClientSummary{}) {
				t.Errorf("summary = %+v, want zero", got)
			}
			if channels, cerr := svc.ReminderChannels(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID); cerr == nil ||
				phiguard.ClientOf(cerr).Code != phiguard.ErrInternal || channels != nil {
				t.Errorf("ReminderChannels = %v, %v; want nil and the internal-code error", channels, cerr)
			}
			// Nothing was appended anywhere, and the error the caller sees is
			// still only the internal code.
			if written := spy.written(); len(written) != 0 {
				t.Errorf("audit events written = %d, want none", len(written))
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestNoEventCarriesEmptyTenantID(t *testing.T) {
	ctx := context.Background()
	svc, _, _, spy := newSpyService(t)
	none := authz.Actor{UserID: adminUser, Role: authz.RoleAdmin, MFAVerified: true}
	a := actor(authz.RoleAdmin, adminUser)

	// Every call whose tenant is refused before any chain is chosen.
	_, _ = svc.GetClientSummary(ctx, tenant, none, clientAID)
	_, _ = svc.GetClientSummary(ctx, "", none, clientAID)
	_, _ = svc.GetClientSummary(ctx, otherTenant, a, clientAID)
	_, _ = svc.ReminderChannels(ctx, "", a, clientAID)
	_, _ = svc.IsOnCareTeam(ctx, otherTenant, a, clinLinked, clientAID)

	events := spy.written()
	if len(events) != 3 {
		t.Fatalf("audit events written = %d, want the 3 cross-tenant refusals only", len(events))
	}
	for _, e := range events {
		if e.TenantID == "" {
			t.Errorf("event with outcome %q carries an empty TenantID", e.Outcome)
		}
		if e.TenantID != tenant {
			t.Errorf("TenantID = %q, want the actor's own tenant %q", e.TenantID, tenant)
		}
		if e.Outcome != "cross_tenant_denied" {
			t.Errorf("Outcome = %q, want cross_tenant_denied", e.Outcome)
		}
	}
	if chains := spy.tenants(); len(chains) != 1 || chains[0] != tenant {
		t.Errorf("chains written = %v, want only the actor's own tenant %q", chains, tenant)
	}
	verifyEveryChain(t, spy)
}
