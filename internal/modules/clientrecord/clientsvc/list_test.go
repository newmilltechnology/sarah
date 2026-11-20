package clientsvc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientapi/clientapitest"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	listTenant      = clientapitest.SeedTenantID
	listOtherTenant = "SYNTH-tenant-list-other"

	listAveryID = clientapitest.SeedClientAveryID
	listBriarID = clientapitest.SeedClientBriarID
	listCorinID = clientapitest.SeedClientCorinID

	listAdminUser    = "SYNTH-user-list-admin"
	listFrontUser    = "SYNTH-user-list-front"
	listClinOnUser   = "SYNTH-user-list-clin-on"
	listClinOffUser  = "SYNTH-user-list-clin-off"
	listDisabledUser = "SYNTH-user-list-disabled"
	listNoTenantUser = "SYNTH-user-list-no-tenant"

	listAveryLegal     = "SYNTH Client Avery"
	listAveryPreferred = "SYNTH Avery"
	listAveryEmail     = "SYNTH-avery@example.invalid"
	listAveryPhone     = "SYNTH-555-0101"

	listBriarLegal = "SYNTH Client Briar"
	listBriarEmail = "SYNTH-briar@example.invalid"
	listBriarPhone = "SYNTH-555-0102"

	listCorinLegal     = "SYNTH Client Corin"
	listCorinPreferred = "SYNTH Corin"
	listCorinEmail     = "SYNTH-corin@example.invalid"
	listCorinPhone     = "SYNTH-555-0103"
)

func listClient(id, legal, preferred, email, phone string, status clientapi.Status) clientrecord.Client {
	return clientrecord.Client{
		ID:            id,
		TenantID:      listTenant,
		LegalName:     legal,
		PreferredName: preferred,
		Email:         email,
		Phone:         phone,
		Status:        status,
		Synthetic:     true,
	}
}

func listClients() []clientrecord.Client {
	return []clientrecord.Client{
		listClient(listAveryID, listAveryLegal, listAveryPreferred, listAveryEmail, listAveryPhone, clientapi.StatusActive),
		listClient(listBriarID, listBriarLegal, "", listBriarEmail, listBriarPhone, clientapi.StatusDischarged),
		listClient(listCorinID, listCorinLegal, listCorinPreferred, listCorinEmail, listCorinPhone, clientapi.StatusArchived),
	}
}

func listSensitiveValues() []string {
	out := make([]string, 0)
	for _, c := range listClients() {
		out = append(out, c.LegalName)
		if c.PreferredName != "" {
			out = append(out, c.PreferredName)
		}
		out = append(out, c.Email, c.Phone)
	}
	return out
}

type listCareTeam struct {
	links map[[3]string]bool
}

func (ct listCareTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	return ct.links[[3]string{tenantID, clinicianUserID, clientRef}]
}

func listTeamLinks() listCareTeam {
	return listCareTeam{links: map[[3]string]bool{
		{listTenant, listClinOnUser, listAveryID}: true,
	}}
}

type listPolicies struct {
	careTeam authz.CareTeam
	switches switches.Set
}

func (p listPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	_ = ctx
	return authz.Policy{
		Tenant:   switches.Tenant{ID: tenantID, Switches: p.switches},
		CareTeam: p.careTeam,
	}, nil
}

type listCountingPolicies struct {
	careTeam authz.CareTeam
	calls    map[string]int
	err      error
}

func newListCountingPolicies(careTeam authz.CareTeam) *listCountingPolicies {
	return &listCountingPolicies{careTeam: careTeam, calls: make(map[string]int)}
}

func (p *listCountingPolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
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

func (p *listCountingPolicies) total() int {
	n := 0
	for _, calls := range p.calls {
		n += calls
	}
	return n
}

type listCountingStore struct {
	inner *MemoryStore
	calls map[string]int
}

func newListCountingStore(inner *MemoryStore) *listCountingStore {
	return &listCountingStore{inner: inner, calls: make(map[string]int)}
}

func (s *listCountingStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	s.calls[tenantID]++
	return s.inner.Get(ctx, tenantID, clientID)
}

func (s *listCountingStore) List(ctx context.Context, tenantID string) ([]clientrecord.Client, error) {
	s.calls[tenantID]++
	return s.inner.List(ctx, tenantID)
}

func (s *listCountingStore) total() int {
	n := 0
	for _, calls := range s.calls {
		n += calls
	}
	return n
}

func listNewMemoryStore(t *testing.T) *MemoryStore {
	t.Helper()
	store := NewMemoryStore()
	for _, c := range listClients() {
		if err := store.Put(c); err != nil {
			t.Fatalf("Put %s: %v", c.ID, err)
		}
	}
	return store
}

func listNewService(t *testing.T, store Store, policies Policies, auditStore audit.Store) *Service {
	t.Helper()
	svc, err := New(store, policies, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func listActor(role authz.Role, userID string) authz.Actor {
	return authz.Actor{TenantID: listTenant, UserID: userID, Role: role, MFAVerified: true}
}

type listGetOnlyStore struct{}

func (listGetOnlyStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	return clientrecord.Client{}, false, nil
}

type listFailingStore struct{}

func (listFailingStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	return clientrecord.Client{}, false, nil
}

func (listFailingStore) List(ctx context.Context, tenantID string) ([]clientrecord.Client, error) {
	_ = ctx
	_ = tenantID
	return nil, errors.New("SYNTH list down")
}

type listFailAuditStore struct{}

func (listFailAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	_ = ctx
	_ = tenantID
	return audit.Event{}, false, nil
}

func (listFailAuditStore) Append(ctx context.Context, e audit.Event) error {
	_ = ctx
	_ = e
	return errors.New("SYNTH audit down")
}

func (listFailAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	_ = ctx
	_ = tenantID
	return nil, nil
}

func TestListAdminSeesEveryClientSorted(t *testing.T) {
	ctx := context.Background()
	store := listNewMemoryStore(t)
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

	got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
	if err != nil {
		t.Fatalf("ListClientSummaries: %v", err)
	}
	want := []clientapi.ClientSummary{
		{ID: listAveryID, DisplayName: listAveryPreferred, Status: clientapi.StatusActive, LegalName: listAveryLegal, PreferredName: listAveryPreferred},
		{ID: listBriarID, DisplayName: listBriarLegal, Status: clientapi.StatusDischarged, LegalName: listBriarLegal},
		{ID: listCorinID, DisplayName: listCorinPreferred, Status: clientapi.StatusArchived, LegalName: listCorinLegal, PreferredName: listCorinPreferred},
	}
	if len(got) != len(want) {
		t.Fatalf("summaries = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("summary %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestListFrontDeskSeesEveryClient(t *testing.T) {
	ctx := context.Background()
	store := listNewMemoryStore(t)
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

	got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleFrontDesk, listFrontUser))
	if err != nil {
		t.Fatalf("ListClientSummaries: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("summaries = %d, want 3", len(got))
	}
	wantIDs := []string{listAveryID, listBriarID, listCorinID}
	for i := range wantIDs {
		if got[i].ID != wantIDs[i] {
			t.Errorf("summary %d ID = %q, want %q", i, got[i].ID, wantIDs[i])
		}
	}
}

func TestListClinicianCareTeamFilter(t *testing.T) {
	ctx := context.Background()
	policies := listPolicies{
		careTeam: listTeamLinks(),
		switches: switches.Set{MinNecessary: switches.Lower},
	}
	cases := []struct {
		name  string
		actor authz.Actor
		want  []string
	}{
		{"on_team", listActor(authz.RoleClinician, listClinOnUser), []string{listAveryID}},
		{"off_team", listActor(authz.RoleClinician, listClinOffUser), []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := listNewMemoryStore(t)
			auditStore := audit.NewMemoryStore()
			svc := listNewService(t, store, policies, auditStore)

			got, err := svc.ListClientSummaries(ctx, listTenant, tc.actor)
			if err != nil {
				t.Fatalf("ListClientSummaries: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("summaries = %d, want %d", len(got), len(tc.want))
			}
			if got == nil && len(tc.want) == 0 {
				t.Error("empty result is a nil slice, want an empty slice")
			}
			for i := range tc.want {
				if got[i].ID != tc.want[i] {
					t.Errorf("summary %d ID = %q, want %q", i, got[i].ID, tc.want[i])
				}
			}

			events, err := auditStore.All(ctx, listTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != len(got) {
				t.Errorf("audit events = %d, want %d", len(events), len(got))
			}
		})
	}
}

func TestListDisabledActorSeesNothing(t *testing.T) {
	ctx := context.Background()
	disabled := listActor(authz.RoleAdmin, listDisabledUser)
	disabled.Disabled = true

	store := listNewMemoryStore(t)
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

	got, err := svc.ListClientSummaries(ctx, listTenant, disabled)
	if err != nil && !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("ListClientSummaries: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want 0", len(got))
	}
	events, err := auditStore.All(ctx, listTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("audit events = %d, want 0", len(events))
	}
}

func TestListActorWithoutTenant(t *testing.T) {
	ctx := context.Background()
	ghost := authz.Actor{UserID: listNoTenantUser, Role: authz.RoleAdmin, MFAVerified: true}

	for _, asked := range []string{listTenant, ""} {
		store := listNewMemoryStore(t)
		auditStore := audit.NewMemoryStore()
		svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

		got, err := svc.ListClientSummaries(ctx, asked, ghost)
		if !errors.Is(err, clientapi.ErrNotFound) {
			t.Errorf("tenant %q: err = %v, want clientapi.ErrNotFound", asked, err)
		}
		if len(got) != 0 {
			t.Errorf("tenant %q: summaries = %d, want 0", asked, len(got))
		}
		for _, tenantID := range []string{listTenant, ""} {
			events, err := auditStore.All(ctx, tenantID)
			if err != nil {
				t.Fatalf("audit All(%q): %v", tenantID, err)
			}
			if len(events) != 0 {
				t.Errorf("tenant %q: audit events in chain %q = %d, want 0", asked, tenantID, len(events))
			}
		}
	}
}

func TestListCrossTenantDenied(t *testing.T) {
	ctx := context.Background()
	inner := listNewMemoryStore(t)
	store := newListCountingStore(inner)
	policies := newListCountingPolicies(listTeamLinks())
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, store, policies, auditStore)

	actor := listActor(authz.RoleAdmin, listAdminUser)
	got, err := svc.ListClientSummaries(ctx, listOtherTenant, actor)
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("cross-tenant err = %v, want clientapi.ErrNotFound", err)
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want 0", len(got))
	}

	events, err := auditStore.All(ctx, listTenant)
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
	if e.TenantID != listTenant {
		t.Errorf("TenantID = %q, want %q", e.TenantID, listTenant)
	}
	if e.ActorUserID != listAdminUser {
		t.Errorf("ActorUserID = %q, want %q", e.ActorUserID, listAdminUser)
	}
	if e.Action != listAction || e.ObjectType != auditObjectType || e.Source != auditSource {
		t.Errorf("Action/ObjectType/Source = %q/%q/%q, want %q/%q/%q",
			e.Action, e.ObjectType, e.Source, listAction, auditObjectType, auditSource)
	}
	other, err := auditStore.All(ctx, listOtherTenant)
	if err != nil {
		t.Fatalf("audit All(requested tenant): %v", err)
	}
	if len(other) != 0 {
		t.Errorf("audit events in the requested tenant's chain = %d, want 0", len(other))
	}
	if store.calls[listOtherTenant] != 0 || policies.calls[listOtherTenant] != 0 {
		t.Errorf("requested tenant: store calls = %d, Policy calls = %d, want 0",
			store.calls[listOtherTenant], policies.calls[listOtherTenant])
	}
	if store.total() != 0 || policies.total() != 0 {
		t.Errorf("store calls = %d, Policy calls = %d, want 0 for a cross-tenant call",
			store.total(), policies.total())
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestListAuditEventsPerReturnedClient(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		actor    authz.Actor
		policies listPolicies
		wantIDs  []string
	}{
		{
			"admin_all",
			listActor(authz.RoleAdmin, listAdminUser),
			listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()},
			[]string{listAveryID, listBriarID, listCorinID},
		},
		{
			"clinician_on_team",
			listActor(authz.RoleClinician, listClinOnUser),
			listPolicies{careTeam: listTeamLinks(), switches: switches.Set{MinNecessary: switches.Lower}},
			[]string{listAveryID},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := listNewMemoryStore(t)
			auditStore := audit.NewMemoryStore()
			svc := listNewService(t, store, tc.policies, auditStore)

			got, err := svc.ListClientSummaries(ctx, listTenant, tc.actor)
			if err != nil {
				t.Fatalf("ListClientSummaries: %v", err)
			}
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("summaries = %d, want %d", len(got), len(tc.wantIDs))
			}

			events, err := auditStore.All(ctx, listTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != len(got) {
				t.Fatalf("audit events = %d, want one per returned client (%d)", len(events), len(got))
			}
			for i, e := range events {
				if e.ObjectID != got[i].ID {
					t.Errorf("event %d ObjectID = %q, want %q", i, e.ObjectID, got[i].ID)
				}
				if e.Outcome != "allowed" {
					t.Errorf("event %d Outcome = %q, want allowed", i, e.Outcome)
				}
				if e.Action != listAction {
					t.Errorf("event %d Action = %q, want %q", i, e.Action, listAction)
				}
				if e.ObjectType != auditObjectType {
					t.Errorf("event %d ObjectType = %q, want %q", i, e.ObjectType, auditObjectType)
				}
				if e.Source != auditSource {
					t.Errorf("event %d Source = %q, want %q", i, e.Source, auditSource)
				}
				if e.TenantID != listTenant {
					t.Errorf("event %d TenantID = %q, want %q", i, e.TenantID, listTenant)
				}
			}
			if filtered := []string{listBriarID, listCorinID}; tc.name == "clinician_on_team" {
				for _, id := range filtered {
					for _, e := range events {
						if e.ObjectID == id {
							t.Errorf("event written for filtered client %q", id)
						}
					}
				}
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
					"PrevHash":    e.PrevHash,
					"Hash":        e.Hash,
				}
				for name, val := range fields {
					for _, sensitive := range listSensitiveValues() {
						if strings.Contains(val, sensitive) {
							t.Errorf("event field %s (%q) contains sensitive value %q", name, val, sensitive)
						}
					}
				}
			}
			if ok, bad := audit.Verify(events); !ok {
				t.Errorf("audit.Verify: not ok at index %d", bad)
			}
		})
	}
}

func TestListStoreNotListStore(t *testing.T) {
	ctx := context.Background()
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, listGetOnlyStore{}, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

	got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
	if err == nil {
		t.Fatal("err = nil, want the internal-code error")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want no data", len(got))
	}

	events, err := auditStore.All(ctx, listTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != "error" {
		t.Errorf("Outcome = %q, want error", e.Outcome)
	}
	if e.Action != listAction || e.ObjectType != auditObjectType || e.Source != auditSource {
		t.Errorf("Action/ObjectType/Source = %q/%q/%q, want %q/%q/%q",
			e.Action, e.ObjectType, e.Source, listAction, auditObjectType, auditSource)
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestListDependencyFailure(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		policyErr bool
		store     Store
	}{
		{"policy_error", true, listNewMemoryStore(t)},
		{"list_error", false, listFailingStore{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			auditStore := audit.NewMemoryStore()
			var policies Policies = listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}
			if tc.policyErr {
				counting := newListCountingPolicies(listTeamLinks())
				counting.err = errors.New("SYNTH policy source down")
				policies = counting
			}
			svc := listNewService(t, tc.store, policies, auditStore)

			got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
			if err == nil {
				t.Fatal("err = nil, want the internal-code error")
			}
			if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
				t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
			}
			if len(got) != 0 {
				t.Errorf("summaries = %d, want no data", len(got))
			}

			events, err := auditStore.All(ctx, listTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			e := events[0]
			if e.Outcome != "error" {
				t.Errorf("Outcome = %q, want error", e.Outcome)
			}
			if e.Action != listAction || e.ObjectType != auditObjectType || e.Source != auditSource {
				t.Errorf("Action/ObjectType/Source = %q/%q/%q, want %q/%q/%q",
					e.Action, e.ObjectType, e.Source, listAction, auditObjectType, auditSource)
			}
			if ok, bad := audit.Verify(events); !ok {
				t.Errorf("audit.Verify: not ok at index %d", bad)
			}
		})
	}
}

func TestListAuditWriteFailure(t *testing.T) {
	ctx := context.Background()
	store := listNewMemoryStore(t)
	svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, listFailAuditStore{})

	got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
	if err == nil {
		t.Fatal("err = nil, want the internal-code error")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("client code = %q, want %q", code, phiguard.ErrInternal)
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want no data", len(got))
	}
	events, err := listFailAuditStore{}.All(ctx, listTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("audit events = %d, want 0", len(events))
	}
}

func TestListSummaryMutationDoesNotChangeStore(t *testing.T) {
	ctx := context.Background()
	store := listNewMemoryStore(t)
	auditStore := audit.NewMemoryStore()
	svc := listNewService(t, store, listPolicies{careTeam: listTeamLinks(), switches: switches.Defaults()}, auditStore)

	got, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
	if err != nil {
		t.Fatalf("ListClientSummaries: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("summaries = %d, want 3", len(got))
	}

	got[0].ID = "SYNTH-tampered-id"
	got[0].DisplayName = "SYNTH-tampered"
	got[0].Status = clientapi.StatusDischarged

	stored, err := store.List(ctx, listTenant)
	if err != nil {
		t.Fatalf("store List: %v", err)
	}
	for _, c := range stored {
		if c.ID == listAveryID {
			if c.LegalName != listAveryLegal || c.PreferredName != listAveryPreferred || c.Status != clientapi.StatusActive {
				t.Errorf("store client changed: legal %q, preferred %q, status %q",
					c.LegalName, c.PreferredName, c.Status)
			}
		}
	}

	again, err := svc.ListClientSummaries(ctx, listTenant, listActor(authz.RoleAdmin, listAdminUser))
	if err != nil {
		t.Fatalf("ListClientSummaries second call: %v", err)
	}
	if again[0].ID != listAveryID || again[0].DisplayName != listAveryPreferred || again[0].Status != clientapi.StatusActive {
		t.Errorf("second summary = %+v, want the original Avery summary", again[0])
	}
}
