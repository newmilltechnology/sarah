package sbsvc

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
	tenantA   = "5e000000-0000-4000-8000-00000000000a"
	tenantB   = "5e000000-0000-4000-8000-00000000000b"
	adminID   = "5e000000-0000-4000-8000-000000000001"
	clinOnID  = "5e000000-0000-4000-8000-000000000002"
	clinOffID = "5e000000-0000-4000-8000-000000000003"
	deskID    = "5e000000-0000-4000-8000-000000000004"
	clientRef = "5e000000-0000-4000-8000-0000000000c1"
	apptRef   = "5e000000-0000-4000-8000-0000000000d1"
)

func npi(first9 string) string { return first9 + string(estapi.NPICheckDigit(first9)) }

type team map[string]bool

func (t team) OnCareTeam(tenantID, clinician, client string) bool {
	return t[tenantID+"|"+clinician+"|"+client]
}

type clients struct{}

func (clients) NameDOBAddress(ctx context.Context, a authz.Actor, ref string) (string, estapi.Date, string, error) {
	if ref != clientRef {
		return "", estapi.Date{}, "", estapi.ErrNotFound
	}
	return "SYNTH Avery Quill", estapi.Date{Year: 1990, Month: time.April, Day: 2}, "1 SYNTH Lane, Synthtown HI 96813", nil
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
		Postal: "96813", DefaultPOS: "11"}, ev); err != nil {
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
	svc, err := NewService(Config{Store: store, Fees: fees, Clients: clients{}, Directory: directory{clinOnID: "SYNTH Dana Reyes"},
		CareTeam: team{tenantA + "|" + clinOnID + "|" + clientRef: true}, Settings: set, Writer: audit.NewWriter(chain),
		Publisher: p, Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	svc.clock = func() time.Time { return time.Date(2027, 1, 5, 19, 0, 0, 0, time.UTC) }
	_, _ = audit.NewRelay(outbox).Run(ctx, tenantA)
	return &rig{chain: chain, outbox: outbox, store: store, set: set, pub: p, svc: svc}
}

func input(diagnoses bool) IssueInput {
	day := func(d int) estapi.Date { return estapi.Date{Year: 2026, Month: time.December, Day: d} }
	in := IssueInput{ClientRef: clientRef, PeriodFrom: day(1), PeriodTo: day(31), Lines: []InputLine{
		{RenderingClinicianID: clinOnID, AppointmentRef: apptRef, Label: "SYNTH Individual therapy", PaidCents: 17_000,
			Line: estapi.ServiceLine{DateOfService: day(8), Code: "90837", Units: 1, ChargeCents: 17_000, PlaceOfService: "11"}},
		{RenderingClinicianID: clinOnID, Label: "SYNTH Individual therapy", PaidCents: 0,
			Line: estapi.ServiceLine{DateOfService: day(1), Code: "90837", Units: 1, ChargeCents: 17_000, PlaceOfService: "10", Modifiers: []string{"95"}}},
	}}
	if diagnoses {
		in.Diagnoses = []string{"F41.1"}
		for i := range in.Lines {
			in.Lines[i].Line.DiagPointers = []int{1}
		}
	}
	return in
}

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
		ok        bool
	}{
		{"admin", asAdmin, true, true},
		{"clinician on team", asClinOn, true, true},
		{"clinician not on team", asClinOff, true, false},
		{"front desk without diagnoses", asDesk, false, true},
		{"front desk with diagnoses", asDesk, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			c, p := r.counts()
			sb, page, err := r.svc.Issue(context.Background(), tc.a, input(tc.diagnoses))
			evs := r.since(c, p)
			if len(evs) != 1 {
				t.Fatalf("wrote %d audit events, want 1", len(evs))
			}
			if !tc.ok {
				if !errors.Is(err, ErrForbidden) || evs[0].Action != ObjectSuperbill+ActRefused {
					t.Fatalf("err = %v, audit %s", err, evs[0].Action)
				}
				return
			}
			if err != nil {
				t.Fatalf("issue: %v", err)
			}
			if evs[0].Action != ObjectSuperbill+ActIssue || evs[0].ObjectID != sb.ID {
				t.Fatalf("audit %+v", evs[0])
			}
			if sb.DocSHA256 != docs.SHA256Hex(page) || sb.ClientAddress == "" || sb.Lines[0].Line.RenderingNPI != npi("100000001") {
				t.Fatalf("issued superbill %+v", sb)
			}
			if !bytes.Contains(page, []byte("SYNTH Counseling LLC")) {
				t.Fatal("page does not name the clinic")
			}
			if len(r.pub.got) != 1 || r.pub.got[0].Name != estapi.EventSuperbillIssued {
				t.Fatalf("published %+v", r.pub.got)
			}
		})
	}
}

func TestIssueRefusals(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	in := input(true)
	in.Lines[0].PaidCents = 17_001
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, estimates.ErrPaid) {
		t.Fatalf("paid above charge: %v", err)
	}
	in = input(true)
	in.Lines[0].Line.DateOfService = estapi.Date{Year: 2027, Month: time.January, Day: 2}
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, estimates.ErrPeriod) {
		t.Fatalf("line outside period: %v", err)
	}
	in = input(true)
	in.Lines[0].RenderingClinicianID = clinOffID
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, ErrNoClinicianBilling) {
		t.Fatalf("clinician without billing: %v", err)
	}
	in = input(true)
	in.Lines[0].AppointmentRef = "not-a-uuid"
	if _, _, err := r.svc.Issue(ctx, asAdmin, in); !errors.Is(err, estimates.ErrAppointment) {
		t.Fatalf("bad appointment ref: %v", err)
	}
	if err := r.set.Set(ctx, tenantA, estimates.SettingEnabled, "false", adminID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.svc.Issue(ctx, asAdmin, input(true)); !errors.Is(err, ErrForbidden) {
		t.Fatalf("module off: %v", err)
	}
	if list, _ := r.store.ListForClient(ctx, tenantA, clientRef); len(list) != 0 {
		t.Fatal("a refused superbill was saved")
	}
}

func TestViewsByRole(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	sb, page, err := r.svc.Issue(ctx, asAdmin, input(true))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.svc.Get(ctx, asClinOn, sb.ID); err != nil || len(got.Diagnoses) != 1 {
		t.Fatalf("clinician on team: %v", err)
	}
	if got, err := r.svc.Get(ctx, asDesk, sb.ID); err != nil || got.Diagnoses != nil || got.Lines[0].Line.DiagPointers != nil {
		t.Fatalf("front desk sees diagnoses: %v", err)
	}
	if _, err := r.svc.Get(ctx, asClinOff, sb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clinician off team: %v", err)
	}
	if _, err := r.svc.Get(ctx, asOther, sb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other clinic: %v", err)
	}
	if p, err := r.svc.Page(ctx, asClinOn, sb.ID); err != nil || !bytes.Equal(p, page) {
		t.Fatalf("page: %v", err)
	}
	if _, err := r.svc.Page(ctx, asDesk, sb.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("front desk page with diagnoses: %v", err)
	}
	if list, err := r.svc.ListForClient(ctx, asDesk, clientRef); err != nil || len(list) != 1 || list[0].Diagnoses != nil {
		t.Fatalf("front desk list: %v", err)
	}
	all, _ := r.chain.All(ctx, tenantA)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain broken at %d", bad)
	}
}

func TestNoValuesInAuditOrErrors(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	_, _, _ = r.svc.Issue(ctx, asAdmin, input(true))
	var errs []error
	_, _, err := r.svc.Issue(ctx, asDesk, input(true))
	errs = append(errs, err)
	bad := input(true)
	bad.Lines[0].PaidCents = 99_999
	_, _, err = r.svc.Issue(ctx, asAdmin, bad)
	errs = append(errs, err)
	values := []string{"SYNTH", "90837", "F41.1", "17000", "99999", npi("100000001"), "Synthtown"}
	all, _ := r.chain.All(ctx, tenantA)
	pend, _ := r.outbox.Pending(ctx, tenantA, 0)
	for _, p := range pend {
		all = append(all, p.Event)
	}
	var texts []string
	for _, e := range errs {
		if e == nil {
			t.Fatal("expected an error")
		}
		texts = append(texts, e.Error())
	}
	for _, e := range all {
		texts = append(texts, strings.Join([]string{e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Source}, " "))
	}
	for _, s := range texts {
		for _, v := range values {
			if strings.Contains(s, v) {
				t.Errorf("%q carries %q", s, v)
			}
		}
	}
}

func TestNewServiceNeedsItsParts(t *testing.T) {
	if _, err := NewService(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
}
