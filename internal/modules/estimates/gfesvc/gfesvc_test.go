package gfesvc

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/docs"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/feesvc"
	"newmill-platform/internal/settings"
)

// Synthetic ids and values only.
const (
	tenantA   = "5c000000-0000-4000-8000-00000000000a"
	tenantB   = "5c000000-0000-4000-8000-00000000000b"
	adminID   = "5c000000-0000-4000-8000-000000000001"
	clinOnID  = "5c000000-0000-4000-8000-000000000002"
	clinOffID = "5c000000-0000-4000-8000-000000000003"
	deskID    = "5c000000-0000-4000-8000-000000000004"
	clientRef = "5c000000-0000-4000-8000-0000000000c1"
	client2   = "5c000000-0000-4000-8000-0000000000c2"
)

func npi(first9 string) string { return first9 + string(estapi.NPICheckDigit(first9)) }

type team map[string]bool

func (t team) OnCareTeam(tenantID, clinician, client string) bool {
	return t[tenantID+"|"+clinician+"|"+client]
}

type clients map[string]string

func (c clients) NameAndDOB(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, error) {
	n, ok := c[ref]
	if !ok {
		return "", estapi.Date{}, estapi.ErrNotFound
	}
	return n, estapi.Date{Year: 1990, Month: time.April, Day: 2}, nil
}

type directory map[string]string

func (d directory) DisplayName(ctx context.Context, tenantID, userID string) (string, bool, error) {
	n, ok := d[userID]
	return n, ok, nil
}

type pubs struct{ got []estapi.DocEvent }

func (p *pubs) Publish(ctx context.Context, e estapi.DocEvent) error {
	p.got = append(p.got, e)
	return nil
}

type rig struct {
	chain  *audit.MemoryStore
	outbox *audit.MemoryOutbox
	store  *MemoryStore
	set    *settings.Settings
	pub    *pubs
	svc    *Service
}

func actor(role authz.Role, user string) authz.Actor {
	return authz.Actor{TenantID: tenantA, UserID: user, Role: role, MFAVerified: true}
}

var (
	asAdmin   = actor(authz.RoleAdmin, adminID)
	asClinOn  = actor(authz.RoleClinician, clinOnID)
	asClinOff = actor(authz.RoleClinician, clinOffID)
	asDesk    = actor(authz.RoleFrontDesk, deskID)
	asNoMFA   = authz.Actor{TenantID: tenantA, UserID: adminID, Role: authz.RoleAdmin}
	asOther   = authz.Actor{TenantID: tenantB, UserID: adminID, Role: authz.RoleAdmin, MFAVerified: true}
)

func newRig(t *testing.T) *rig {
	t.Helper()
	ctx := context.Background()
	chain := audit.NewMemoryStore()
	outbox := audit.NewMemoryOutbox(chain)
	fees := feesvc.NewMemoryStore(outbox)
	ev := audit.Event{TenantID: tenantA}
	if err := fees.PutIdentity(ctx, estimates.BillingIdentity{TenantID: tenantA, LegalName: "SYNTH Counseling LLC",
		NPI: npi("100000000"), TIN: "001234567", AddressLine1: "1 SYNTH Way", City: "Synthtown", State: "HI",
		Postal: "96813", Phone: "555-0100", DefaultPOS: "11"}, ev); err != nil {
		t.Fatal(err)
	}
	if err := fees.PutClinician(ctx, estimates.ClinicianBilling{TenantID: tenantA, UserID: clinOnID, NPI: npi("100000001"),
		LicenceType: "LMFT", LicenceState: "HI"}, ev); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry()
	if err := reg.Register(estimates.Settings()...); err != nil {
		t.Fatal(err)
	}
	set := &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()}
	store := NewMemoryStore(outbox)
	p := &pubs{}
	svc, err := NewService(Config{
		Store: store, Fees: fees, Clients: clients{clientRef: "SYNTH Avery Quill", client2: "SYNTH Blair Penn"},
		Directory: directory{clinOnID: "SYNTH Dana Reyes"},
		CareTeam:  team{tenantA + "|" + clinOnID + "|" + clientRef: true},
		Settings:  set, Writer: audit.NewWriter(chain), Publisher: p, Source: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.clock = func() time.Time { return time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC) }
	// Drop the fixture's own pending records so each test counts only its own.
	_, _ = audit.NewRelay(outbox).Run(ctx, tenantA)
	return &rig{chain: chain, outbox: outbox, store: store, set: set, pub: p, svc: svc}
}

func input(diagnoses bool) IssueInput {
	in := IssueInput{
		ClientRef: clientRef, PrimaryService: "SYNTH weekly individual therapy", Delivery: "paper",
		Lines: []estimates.GFELine{{RenderingClinicianID: clinOnID, Label: "SYNTH Individual therapy, 53+ minutes",
			Line: estapi.ServiceLine{DateOfService: estapi.Date{Year: 2026, Month: time.December, Day: 1}, Code: "90837",
				Units: 1, ChargeCents: 17_000, PlaceOfService: "11"}}},
		Recurring: &estimates.RecurringScope{Every: "week", Count: 12,
			From: estapi.Date{Year: 2026, Month: time.December, Day: 1}, To: estapi.Date{Year: 2027, Month: time.February, Day: 16}},
	}
	if diagnoses {
		in.Diagnoses = []string{"F41.1"}
		in.Lines[0].Line.DiagPointers = []int{1}
	}
	return in
}

// since returns the audit events written for tenantA after the counts in m.
func (r *rig) counts() (int, int) {
	all, _ := r.chain.All(context.Background(), tenantA)
	p, _ := r.outbox.Pending(context.Background(), tenantA, 0)
	return len(all), len(p)
}

func (r *rig) since(c, p int) []audit.Event {
	all, _ := r.chain.All(context.Background(), tenantA)
	pend, _ := r.outbox.Pending(context.Background(), tenantA, 0)
	out := append([]audit.Event(nil), all[c:]...)
	for _, e := range pend[p:] {
		out = append(out, e.Event)
	}
	return out
}

func TestIssueByRole(t *testing.T) {
	cases := []struct {
		name      string
		a         authz.Actor
		diagnoses bool
		deskOff   bool
		ok        bool
	}{
		{"admin", asAdmin, true, false, true},
		{"clinician on team", asClinOn, true, false, true},
		{"clinician not on team", asClinOff, false, false, false},
		{"front desk without diagnoses", asDesk, false, false, true},
		{"front desk with diagnoses", asDesk, true, false, false},
		{"front desk when the clinic says no", asDesk, false, true, false},
		{"admin without MFA", asNoMFA, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			if tc.deskOff {
				if err := r.set.Set(context.Background(), tenantA, estimates.SettingFrontDeskIssue, "false", adminID, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			c, p := r.counts()
			g, page, err := r.svc.Issue(context.Background(), tc.a, input(tc.diagnoses))
			evs := r.since(c, p)
			if len(evs) != 1 {
				t.Fatalf("wrote %d audit events, want 1", len(evs))
			}
			if !tc.ok {
				if !errors.Is(err, ErrForbidden) || evs[0].Action != ObjectGFE+ActRefused {
					t.Fatalf("err = %v, audit %s; want forbidden and refused", err, evs[0].Action)
				}
				return
			}
			if err != nil {
				t.Fatalf("issue: %v", err)
			}
			if evs[0].Action != ObjectGFE+ActIssue || evs[0].ObjectID != g.ID || evs[0].Outcome != OutcomeAllowed {
				t.Fatalf("audit %+v", evs[0])
			}
			if g.Status != estimates.Issued || g.DocSHA256 != docs.SHA256Hex(page) || g.ClientName != "SYNTH Avery Quill" {
				t.Fatalf("issued estimate %+v", g)
			}
			if g.Lines[0].Line.RenderingNPI != npi("100000001") {
				t.Fatal("rendering NPI not filled from clinician billing")
			}
			if !bytes.Contains(page, []byte("SYNTH Counseling LLC")) || !bytes.Contains(page, []byte("SYNTH Dana Reyes")) {
				t.Fatal("page does not name the clinic and the clinician")
			}
			if len(r.pub.got) != 1 || r.pub.got[0].Name != estapi.EventGFEIssued || r.pub.got[0].DocumentID != g.ID {
				t.Fatalf("published %+v", r.pub.got)
			}
		})
	}
}

func TestModuleOffRefusesIssue(t *testing.T) {
	r := newRig(t)
	if err := r.set.Set(context.Background(), tenantA, estimates.SettingEnabled, "false", adminID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.svc.Issue(context.Background(), asAdmin, input(false)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("issue with the module off: %v", err)
	}
}

func TestIssueRefusals(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	in := input(false)
	in.Delivery = "fax"
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, ErrDelivery) {
		t.Fatalf("bad delivery: %v", err)
	}
	in = input(false)
	in.Lines[0].RenderingClinicianID = clinOffID
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, ErrNoClinicianBilling) {
		t.Fatalf("clinician without billing: %v", err)
	}
	in = input(false)
	in.Recurring.To = estapi.Date{Year: 2027, Month: time.December, Day: 2}
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, estimates.ErrRecurring) {
		t.Fatalf("scope over 12 months: %v", err)
	}
	in = input(false)
	in.SupersedesID = "5c000000-0000-4000-8000-0000000000f9"
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, ErrNotSupersedable) {
		t.Fatalf("supersede unknown: %v", err)
	}
	if list, _ := r.store.ListForClient(ctx, tenantA, clientRef); len(list) != 0 {
		t.Fatal("a refused estimate was saved")
	}
}

func TestSupersede(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	first, _, err := r.svc.Issue(ctx, asAdmin, input(true))
	if err != nil {
		t.Fatal(err)
	}
	in := input(true)
	in.SupersedesID = first.ID
	in.Lines[0].Line.ChargeCents = 18_000
	c, p := r.counts()
	second, _, err := r.svc.Issue(ctx, asClinOn, in)
	if err != nil {
		t.Fatalf("supersede: %v", err)
	}
	evs := r.since(c, p)
	if len(evs) != 2 || evs[1].Action != ObjectGFE+ActSupersede || evs[1].ObjectID != first.ID {
		t.Fatalf("supersede audit %+v", evs)
	}
	old, _ := r.store.Get(ctx, tenantA, first.ID)
	if old.Status != estimates.Superseded {
		t.Fatalf("old status %s", old.Status)
	}
	if got := r.pub.got[len(r.pub.got)-1]; got.Name != estapi.EventGFESuperseded || got.DocumentID != first.ID {
		t.Fatalf("published %+v", got)
	}
	// A superseded estimate cannot be superseded again, nor one of another client.
	in.SupersedesID = first.ID
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, ErrNotSupersedable) {
		t.Fatalf("supersede twice: %v", err)
	}
	other := input(false)
	other.ClientRef, other.SupersedesID = client2, second.ID
	if _, _, err := r.svc.Issue(ctx, asAdmin, other); !errors.Is(err, ErrNotSupersedable) {
		t.Fatalf("supersede another client's: %v", err)
	}
}

func TestViewsByRole(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	g, page, err := r.svc.Issue(ctx, asAdmin, input(true))
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.Get(ctx, asClinOn, g.ID)
	if err != nil || len(got.Diagnoses) != 1 {
		t.Fatalf("clinician on team Get: %+v, %v", got.Diagnoses, err)
	}
	got, err = r.svc.Get(ctx, asDesk, g.ID)
	if err != nil || got.Diagnoses != nil || got.Lines[0].Line.DiagPointers != nil {
		t.Fatalf("front desk sees diagnoses: %+v, %v", got, err)
	}
	if _, err := r.svc.Get(ctx, asClinOff, g.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clinician off team Get: %v", err)
	}
	if _, err := r.svc.Get(ctx, asOther, g.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another clinic Get: %v", err)
	}
	p2, err := r.svc.Page(ctx, asAdmin, g.ID)
	if err != nil || !bytes.Equal(p2, page) {
		t.Fatalf("page is not the issued page: %v", err)
	}
	if _, err := r.svc.Page(ctx, asDesk, g.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("front desk page with diagnoses: %v", err)
	}
	list, err := r.svc.ListForClient(ctx, asDesk, clientRef)
	if err != nil || len(list) != 1 || list[0].Diagnoses != nil {
		t.Fatalf("front desk list: %+v, %v", list, err)
	}
	if _, err := r.svc.ListForClient(ctx, asClinOff, clientRef); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician off team list: %v", err)
	}
	// Every view and refusal above went straight to the chain.
	all, _ := r.chain.All(ctx, tenantA)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain broken at %d", bad)
	}
}

func TestNoValuesInAuditOrErrors(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	g, _, _ := r.svc.Issue(ctx, asAdmin, input(true))
	var errs []error
	_, _, err := r.svc.Issue(ctx, asDesk, input(true))
	errs = append(errs, err)
	bad := input(true)
	bad.Lines[0].Line.Code = "9083"
	_, _, err = r.svc.Issue(ctx, asAdmin, bad)
	errs = append(errs, err)
	_, err = r.svc.Get(ctx, asClinOff, g.ID)
	errs = append(errs, err)
	values := []string{"SYNTH", "90837", "F41.1", "17000", "170.00", npi("100000001"), "1990"}
	for _, e := range errs {
		if e == nil {
			t.Fatal("expected an error")
		}
		for _, v := range values {
			if strings.Contains(e.Error(), v) {
				t.Errorf("error carries %q: %v", v, e)
			}
		}
	}
	all, _ := r.chain.All(ctx, tenantA)
	pend, _ := r.outbox.Pending(ctx, tenantA, 0)
	for _, p := range pend {
		all = append(all, p.Event)
	}
	for _, e := range all {
		s := strings.Join([]string{e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Source}, " ")
		for _, v := range values {
			if strings.Contains(s, v) {
				t.Errorf("audit carries %q: %s", v, s)
			}
		}
	}
}

func TestNewServiceNeedsItsParts(t *testing.T) {
	if _, err := NewService(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
}
