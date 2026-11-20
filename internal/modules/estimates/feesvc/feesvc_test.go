package feesvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
)

// Synthetic ids and values only.
const (
	tenantA   = "5a000000-0000-4000-8000-00000000000a"
	tenantB   = "5a000000-0000-4000-8000-00000000000b"
	adminID   = "5a000000-0000-4000-8000-000000000001"
	clinOnID  = "5a000000-0000-4000-8000-000000000002"
	clinOffID = "5a000000-0000-4000-8000-000000000003"
	deskID    = "5a000000-0000-4000-8000-000000000004"
	otherID   = "5a000000-0000-4000-8000-000000000005"
	clientRef = "5a000000-0000-4000-8000-0000000000c1"
	typeID    = "5a000000-0000-4000-8000-0000000000e1"

	synthCode  = "90837"
	synthLabel = "SYNTH individual therapy 53 minutes"
	synthPrice = int64(17_345)
	synthTIN   = "001234567"
)

// npi returns a valid synthetic NPI built from 9 digits, so no real
// provider's number is ever written here.
func npi(first9 string) string { return first9 + string(estapi.NPICheckDigit(first9)) }

type team map[string]bool

func (t team) OnCareTeam(tenantID, clinician, client string) bool {
	return t[tenantID+"|"+clinician+"|"+client]
}

type rig struct {
	chain  *audit.MemoryStore
	outbox *audit.MemoryOutbox
	store  *MemoryStore
	svc    *Service
}

func newRig(t *testing.T) *rig {
	t.Helper()
	chain := audit.NewMemoryStore()
	outbox := audit.NewMemoryOutbox(chain)
	store := NewMemoryStore(outbox)
	svc, err := NewService(store, audit.NewWriter(chain), team{tenantA + "|" + clinOnID + "|" + clientRef: true}, "test")
	if err != nil {
		t.Fatal(err)
	}
	svc.clock = func() time.Time { return time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC) }
	return &rig{chain: chain, outbox: outbox, store: store, svc: svc}
}

// events returns every audit event of tenant, chained and pending.
func (r *rig) events(t *testing.T, tenant string) []audit.Event {
	t.Helper()
	all, _ := r.chain.All(context.Background(), tenant)
	return append(all, r.pending(tenant)...)
}

func (r *rig) pending(tenant string) []audit.Event {
	pend, _ := r.outbox.Pending(context.Background(), tenant, 0)
	var out []audit.Event
	for _, p := range pend {
		out = append(out, p.Event)
	}
	return out
}

// mark remembers how long tenant's chain and outbox are.
type mark struct{ chain, pending int }

func (r *rig) mark(tenant string) mark {
	all, _ := r.chain.All(context.Background(), tenant)
	return mark{len(all), len(r.pending(tenant))}
}

// since returns the events written to tenant after m, chain first.
func (r *rig) since(tenant string, m mark) []audit.Event {
	all, _ := r.chain.All(context.Background(), tenant)
	return append(all[m.chain:], r.pending(tenant)[m.pending:]...)
}

func actor(role authz.Role, user string) authz.Actor {
	return authz.Actor{TenantID: tenantA, UserID: user, Role: role, MFAVerified: true}
}

var (
	asAdmin     = actor(authz.RoleAdmin, adminID)
	asClinOn    = actor(authz.RoleClinician, clinOnID)
	asClinOff   = actor(authz.RoleClinician, clinOffID)
	asDesk      = actor(authz.RoleFrontDesk, deskID)
	asDisabled  = authz.Actor{TenantID: tenantA, UserID: adminID, Role: authz.RoleAdmin, MFAVerified: true, Disabled: true}
	asNoMFA     = authz.Actor{TenantID: tenantA, UserID: adminID, Role: authz.RoleAdmin}
	asOtherClin = authz.Actor{TenantID: tenantB, UserID: otherID, Role: authz.RoleAdmin, MFAVerified: true}
)

func fee() estimates.FeeEntry {
	return estimates.FeeEntry{AppointmentTypeID: typeID, Code: synthCode, Label: synthLabel, PriceCents: synthPrice, DefaultUnits: 1, Active: true}
}

func identity() estimates.BillingIdentity {
	return estimates.BillingIdentity{LegalName: "SYNTH Counseling LLC", NPI: npi("100000000"), TIN: "00-1234567",
		AddressLine1: "1 SYNTH Way", City: "Synthtown", State: "HI", Postal: "96813", DefaultPOS: "11"}
}

func clinician(user string) estimates.ClinicianBilling {
	return estimates.ClinicianBilling{UserID: user, NPI: npi("100000001"), LicenceType: "LMFT", LicenceState: "HI", Taxonomy: "106H00000X"}
}

// seed puts one fee, the identity, clinician billing for clinOnID and a
// self-pay flag in tenantA as admin, and returns the fee.
func (r *rig) seed(t *testing.T) estimates.FeeEntry {
	t.Helper()
	ctx := context.Background()
	f, err := r.svc.PutFee(ctx, asAdmin, fee())
	if err != nil {
		t.Fatalf("seed fee: %v", err)
	}
	if err := r.svc.PutIdentity(ctx, asAdmin, identity()); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if err := r.svc.PutClinician(ctx, asAdmin, clinician(clinOnID)); err != nil {
		t.Fatalf("seed clinician: %v", err)
	}
	if err := r.svc.PutSelfPay(ctx, asAdmin, clientRef, false); err != nil {
		t.Fatalf("seed self-pay: %v", err)
	}
	return f
}

type op struct {
	name   string
	object string
	write  bool
	call   func(*Service, authz.Actor) error
}

func ops() []op {
	ctx := context.Background()
	return []op{
		{"ListFees", ObjectFee, false, func(s *Service, a authz.Actor) error { _, err := s.ListFees(ctx, a); return err }},
		{"PutFee", ObjectFee, true, func(s *Service, a authz.Actor) error {
			f := fee()
			f.Code, f.AppointmentTypeID = "90834", ""
			_, err := s.PutFee(ctx, a, f)
			return err
		}},
		{"GetIdentity", ObjectIdentity, false, func(s *Service, a authz.Actor) error { _, _, err := s.GetIdentity(ctx, a); return err }},
		{"PutIdentity", ObjectIdentity, true, func(s *Service, a authz.Actor) error { return s.PutIdentity(ctx, a, identity()) }},
		{"GetClinicianSelf", ObjectClinician, false, func(s *Service, a authz.Actor) error {
			_, _, err := s.GetClinician(ctx, a, clinOnID)
			return err
		}},
		{"PutClinicianSelf", ObjectClinician, true, func(s *Service, a authz.Actor) error { return s.PutClinician(ctx, a, clinician(clinOnID)) }},
		{"GetSelfPay", ObjectSelfPay, false, func(s *Service, a authz.Actor) error { _, _, err := s.GetSelfPay(ctx, a, clientRef); return err }},
		{"PutSelfPay", ObjectSelfPay, true, func(s *Service, a authz.Actor) error { return s.PutSelfPay(ctx, a, clientRef, true) }},
		{"ListServices", ObjectFee, false, func(s *Service, a authz.Actor) error { _, err := s.ListServices(ctx, tenantA, a); return err }},
		{"GetService", ObjectFee, false, func(s *Service, a authz.Actor) error { _, err := s.GetService(ctx, tenantA, a, synthCode); return err }},
		{"PriceForAppointmentType", ObjectFee, false, func(s *Service, a authz.Actor) error {
			_, _, err := s.PriceForAppointmentType(ctx, tenantA, a, typeID)
			return err
		}},
	}
}

func TestPermissions(t *testing.T) {
	// allowed[actor][op]; ops not listed are refused.
	actors := []struct {
		name    string
		a       authz.Actor
		allowed map[string]bool
	}{
		{"admin", asAdmin, map[string]bool{"ListFees": true, "PutFee": true, "GetIdentity": true, "PutIdentity": true,
			"GetClinicianSelf": true, "PutClinicianSelf": true, "GetSelfPay": true, "PutSelfPay": true,
			"ListServices": true, "GetService": true, "PriceForAppointmentType": true}},
		{"clinician on team, own billing", asClinOn, map[string]bool{"ListFees": true, "GetIdentity": true,
			"GetClinicianSelf": true, "PutClinicianSelf": true, "GetSelfPay": true, "PutSelfPay": true,
			"ListServices": true, "GetService": true, "PriceForAppointmentType": true}},
		{"clinician not on team, not own billing", asClinOff, map[string]bool{"ListFees": true, "GetIdentity": true,
			"ListServices": true, "GetService": true, "PriceForAppointmentType": true}},
		{"front desk", asDesk, map[string]bool{"ListFees": true, "GetIdentity": true, "GetSelfPay": true, "PutSelfPay": true,
			"ListServices": true, "GetService": true, "PriceForAppointmentType": true}},
		{"disabled admin", asDisabled, nil},
		{"admin without MFA", asNoMFA, nil},
	}
	for _, ac := range actors {
		for _, o := range ops() {
			t.Run(ac.name+"/"+o.name, func(t *testing.T) {
				r := newRig(t)
				r.seed(t)
				m := r.mark(tenantA)
				err := o.call(r.svc, ac.a)
				evs := r.since(tenantA, m)
				if len(evs) != 1 {
					t.Fatalf("wrote %d audit events, want 1", len(evs))
				}
				e := evs[0]
				if ac.allowed[o.name] {
					if err != nil {
						t.Fatalf("refused: %v", err)
					}
					act := ActView
					if o.write {
						act = ActChange
					}
					if e.Action != o.object+act || e.Outcome != OutcomeAllowed {
						t.Fatalf("audit %s/%s, want %s/allowed", e.Action, e.Outcome, o.object+act)
					}
					return
				}
				if !errors.Is(err, ErrForbidden) {
					t.Fatalf("err = %v, want forbidden", err)
				}
				if e.Action != o.object+ActRefused || e.Outcome != OutcomeDenied {
					t.Fatalf("audit %s/%s, want %s/denied", e.Action, e.Outcome, o.object+ActRefused)
				}
			})
		}
	}
}

func TestOtherClinicSeesNothing(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	ctx := context.Background()
	// Its own clinic: nothing there.
	list, err := r.svc.ListFees(ctx, asOtherClin)
	if err != nil || len(list) != 0 {
		t.Fatalf("other clinic ListFees = %d, %v", len(list), err)
	}
	if _, ok, err := r.svc.GetIdentity(ctx, asOtherClin); ok || err != nil {
		t.Fatalf("other clinic sees an identity: %v %v", ok, err)
	}
	// Asking for clinic A through the published API is refused, and the
	// refusal is written to the asker's own chain, not A's.
	beforeA := len(r.events(t, tenantA))
	for _, o := range ops() {
		if o.name != "ListServices" && o.name != "GetService" && o.name != "PriceForAppointmentType" {
			continue
		}
		if err := o.call(r.svc, asOtherClin); !errors.Is(err, ErrForbidden) {
			t.Fatalf("%s from another clinic: %v", o.name, err)
		}
	}
	if len(r.events(t, tenantA)) != beforeA {
		t.Fatal("another clinic's refusal landed in clinic A's chain")
	}
	if _, err := r.svc.IsSelfPay(ctx, tenantA, asOtherClin, clientRef); !errors.Is(err, ErrForbidden) {
		t.Fatalf("IsSelfPay from another clinic: %v", err)
	}
}

func TestNoValuesInAuditOrErrors(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	ctx := context.Background()
	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	bad := fee()
	bad.Label = ""
	_, err := r.svc.PutFee(ctx, asAdmin, bad)
	collect(err)
	_, err = r.svc.PutFee(ctx, asDesk, fee())
	collect(err)
	badID := identity()
	badID.TIN = "00123"
	collect(r.svc.PutIdentity(ctx, asAdmin, badID))
	collect(r.svc.PutIdentity(ctx, asClinOn, identity()))
	collect(r.svc.PutClinician(ctx, asClinOff, clinician(clinOnID)))
	_, err = r.svc.GetService(ctx, tenantA, asOtherClin, synthCode)
	collect(err)
	_, err = r.svc.PutFee(ctx, asAdmin, fee()) // duplicate active
	collect(err)
	if len(errs) != 7 {
		t.Fatalf("got %d errors, want 7", len(errs))
	}
	secrets := []string{synthCode, synthLabel, "17345", "173.45", synthTIN, "1234567", identity().NPI, clinician(clinOnID).NPI, "SYNTH"}
	check := func(where, s string) {
		for _, v := range secrets {
			if strings.Contains(s, v) {
				t.Errorf("%s carries a value: %q", where, s)
			}
		}
	}
	for _, e := range errs {
		check("error", e.Error())
	}
	for _, tenant := range []string{tenantA, tenantB} {
		for _, e := range r.events(t, tenant) {
			check("audit", strings.Join([]string{e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Source}, " "))
		}
	}
}

func TestValidationRefusedAndAudited(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	bad := fee()
	bad.Code = "9083"
	m := r.mark(tenantA)
	if _, err := r.svc.PutFee(ctx, asAdmin, bad); !errors.Is(err, estimates.ErrCode) {
		t.Fatalf("err = %v, want ErrCode", err)
	}
	evs := r.since(tenantA, m)
	if len(evs) != 1 || evs[0].Action != ObjectFee+ActRefused || evs[0].Outcome != OutcomeDenied {
		t.Fatalf("validation failure not audited as refused: %+v", evs)
	}
	if list, _ := r.store.ListFees(ctx, tenantA); len(list) != 0 {
		t.Fatal("an invalid fee was saved")
	}
	if _, _, err := r.svc.GetSelfPay(ctx, asAdmin, "not-a-uuid"); !errors.Is(err, estimates.ErrClientRef) {
		t.Fatalf("bad client ref: %v", err)
	}
}

func TestRetireHidesFromPublishedReads(t *testing.T) {
	r := newRig(t)
	f := r.seed(t)
	ctx := context.Background()
	f.Active = false
	if _, err := r.svc.PutFee(ctx, asAdmin, f); err != nil {
		t.Fatalf("retire: %v", err)
	}
	list, err := r.svc.ListFees(ctx, asAdmin)
	if err != nil || len(list) != 1 || list[0].Active {
		t.Fatalf("ListFees after retire = %+v, %v", list, err)
	}
	svcs, err := r.svc.ListServices(ctx, tenantA, asDesk)
	if err != nil || len(svcs) != 0 {
		t.Fatalf("ListServices after retire = %+v, %v", svcs, err)
	}
	if _, err := r.svc.GetService(ctx, tenantA, asDesk, synthCode); !errors.Is(err, estapi.ErrNotFound) {
		t.Fatalf("GetService after retire: %v", err)
	}
	if _, ok, err := r.svc.PriceForAppointmentType(ctx, tenantA, asDesk, typeID); ok || err != nil {
		t.Fatalf("PriceForAppointmentType after retire: %v %v", ok, err)
	}
	// A new active entry for the same code is allowed once the old one is
	// retired.
	if _, err := r.svc.PutFee(ctx, asAdmin, fee()); err != nil {
		t.Fatalf("re-add after retire: %v", err)
	}
}

func TestPriceForAppointmentType(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	ctx := context.Background()
	got, ok, err := r.svc.PriceForAppointmentType(ctx, tenantA, asClinOff, typeID)
	if err != nil || !ok {
		t.Fatalf("mapped type: %v %v", ok, err)
	}
	if got.Code != synthCode || got.PriceCents != synthPrice || got.Label != synthLabel || !got.Active {
		t.Fatalf("mapped type returned %+v", got)
	}
	_, ok, err = r.svc.PriceForAppointmentType(ctx, tenantA, asClinOff, "5a000000-0000-4000-8000-0000000000e2")
	if err != nil || ok {
		t.Fatalf("unmapped type: %v %v", ok, err)
	}
	s, err := r.svc.GetService(ctx, tenantA, asDesk, synthCode)
	if err != nil || s.PriceCents != synthPrice {
		t.Fatalf("GetService = %+v, %v", s, err)
	}
	if _, err := r.svc.GetService(ctx, tenantA, asDesk, "90791"); !errors.Is(err, estapi.ErrNotFound) {
		t.Fatalf("missing code: %v", err)
	}
}

func TestDuplicateActive(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	ctx := context.Background()
	if _, err := r.svc.PutFee(ctx, asAdmin, fee()); !errors.Is(err, ErrDuplicateActive) {
		t.Fatalf("second active code: %v", err)
	}
	other := fee()
	other.Code = "90834"
	m := r.mark(tenantA)
	if _, err := r.svc.PutFee(ctx, asAdmin, other); !errors.Is(err, ErrDuplicateActive) {
		t.Fatalf("second active appointment type: %v", err)
	}
	evs := r.since(tenantA, m)
	if len(evs) != 1 || evs[0].Action != ObjectFee+ActChange || evs[0].Outcome != OutcomeError {
		t.Fatalf("store refusal audited as %+v", evs)
	}
	inactive := fee()
	inactive.Active = false
	if _, err := r.svc.PutFee(ctx, asAdmin, inactive); err != nil {
		t.Fatalf("inactive duplicate refused: %v", err)
	}
}

func TestUpdateUnknownFee(t *testing.T) {
	r := newRig(t)
	f := fee()
	f.ID = "5a000000-0000-4000-8000-0000000000f9"
	if _, err := r.svc.PutFee(context.Background(), asAdmin, f); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown: %v", err)
	}
}

func TestSelfPay(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	v, err := r.svc.IsSelfPay(ctx, tenantA, asDesk, clientRef)
	if err != nil || !v {
		t.Fatalf("unset flag = %v, %v; want true", v, err)
	}
	if err := r.svc.PutSelfPay(ctx, asClinOn, clientRef, false); err != nil {
		t.Fatal(err)
	}
	v, err = r.svc.IsSelfPay(ctx, tenantA, asDesk, clientRef)
	if err != nil || v {
		t.Fatalf("flag set false = %v, %v", v, err)
	}
	if _, err := r.svc.IsSelfPay(ctx, tenantA, asClinOff, clientRef); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician off team: %v", err)
	}
	noTeam, _ := NewService(r.store, audit.NewWriter(r.chain), nil, "test")
	if _, _, err := noTeam.GetSelfPay(ctx, asClinOn, clientRef); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician with no care team source: %v", err)
	}
}

func TestIdentityStoresNineDigitTIN(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	b, ok, err := r.svc.GetIdentity(context.Background(), asDesk)
	if err != nil || !ok {
		t.Fatalf("GetIdentity: %v %v", ok, err)
	}
	if b.TIN != synthTIN || b.TenantID != tenantA {
		t.Fatal("identity not stored as 9-digit TIN in the actor's clinic")
	}
}

func TestChangesWaitInOutboxAndChainVerifies(t *testing.T) {
	r := newRig(t)
	r.seed(t)
	ctx := context.Background()
	pend, _ := r.outbox.Pending(ctx, tenantA, 0)
	if len(pend) != 4 {
		t.Fatalf("pending changes = %d, want 4", len(pend))
	}
	if _, err := audit.NewRelay(r.outbox).Run(ctx, tenantA); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.ListFees(ctx, asAdmin); err != nil {
		t.Fatal(err)
	}
	all, _ := r.chain.All(ctx, tenantA)
	if ok, bad := audit.Verify(all); !ok || len(all) != 5 {
		t.Fatalf("chain verify ok=%v first bad=%d len=%d", ok, bad, len(all))
	}
}

type failingWriter struct{ audit.MemoryStore }

func (f *failingWriter) AppendChained(context.Context, []audit.Event) error {
	return errors.New("synthetic chain failure")
}

func TestUnauditedViewReturnsNothing(t *testing.T) {
	chain := audit.NewMemoryStore()
	store := NewMemoryStore(audit.NewMemoryOutbox(chain))
	broken := &failingWriter{}
	svc, _ := NewService(store, audit.NewWriter(broken), nil, "test")
	f := fee()
	f.ID, f.TenantID = "5a000000-0000-4000-8000-0000000000f1", tenantA
	_ = store.InsertFee(context.Background(), f, audit.Event{TenantID: tenantA})
	list, err := svc.ListFees(context.Background(), asAdmin)
	if !errors.Is(err, ErrAudit) || list != nil {
		t.Fatalf("unaudited view returned %v, %v", list, err)
	}
	svcs, err := svc.ListServices(context.Background(), tenantA, asAdmin)
	if !errors.Is(err, ErrAudit) || svcs != nil {
		t.Fatalf("unaudited ListServices returned %v, %v", svcs, err)
	}
}

func TestNewServiceNeedsStoreAndWriter(t *testing.T) {
	if _, err := NewService(nil, audit.NewWriter(audit.NewMemoryStore()), nil, ""); err == nil {
		t.Fatal("nil store accepted")
	}
	if _, err := NewService(NewMemoryStore(audit.NewMemoryOutbox(audit.NewMemoryStore())), nil, nil, ""); err == nil {
		t.Fatal("nil writer accepted")
	}
}
