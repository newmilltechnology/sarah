package propsvc

import (
	"context"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	synthTenant    = "7e7e7e7e-0000-4000-8000-000000000001"
	synthOther     = "7e7e7e7e-0000-4000-8000-000000000002"
	synthAdmin     = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthDesk      = "7e7e7e7e-0000-4000-8000-0000000000f1"
	synthClinician = "7e7e7e7e-0000-4000-8000-0000000000c1"
)

var synthNow = time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC)

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}}, nil
}

type config struct{ c property.Config }

func (c *config) Config(ctx context.Context, tenantID string) (property.Config, error) {
	return c.c, nil
}

type fixture struct {
	svc   *Service
	store *MemoryStore
	log   *audit.MemoryStore
	cfg   *config
	proc  *fakeproc.Fake
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := property.DefaultConfig()
	cfg.Enabled, cfg.TakeCards = true, true
	f := &fixture{store: NewMemoryStore(), log: audit.NewMemoryStore(), cfg: &config{cfg}, proc: fakeproc.New(), now: synthNow}
	var err error
	f.svc, err = NewService(f.store, policies{}, audit.NewWriter(f.log), f.proc, f.cfg, func() time.Time { return f.now })
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

var (
	admin = actor(synthAdmin, authz.RoleAdmin)
	desk  = actor(synthDesk, authz.RoleFrontDesk)
	clin  = actor(synthClinician, authz.RoleClinician)
	stray = authz.Actor{TenantID: synthOther, UserID: synthAdmin, Role: authz.RoleAdmin, MFAVerified: true}
)

func code(err error) phiguard.Code {
	if ce := phiguard.ClientOf(err); ce != nil {
		return ce.Code
	}
	return ""
}

// chain verifies the audit chain and that no event holds data: ids and
// fixed words only.
func chain(t *testing.T, log *audit.MemoryStore) []audit.Event {
	t.Helper()
	all, _ := log.All(context.Background(), synthTenant)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	for _, e := range all {
		if e.ObjectID != "" && !ids.IsUUID(e.ObjectID) {
			t.Errorf("audit object id is not a uuid: %+v", e)
		}
		for _, v := range []string{e.Action, e.ObjectType, e.Outcome, e.Source} {
			if strings.ContainsAny(v, "0123456789@+") || strings.Contains(v, "SYNTH") || strings.Contains(v, "USD") {
				t.Errorf("audit event holds data: %+v", e)
			}
		}
	}
	return all
}

func has(events []audit.Event, action, outcome string) bool {
	for _, e := range events {
		if e.Action == action && e.Outcome == outcome {
			return true
		}
	}
	return false
}

// world builds one property, one unit, two residents and an active lease.
type world struct {
	prop   property.Property
	unit   property.Unit
	r1, r2 property.Resident
	lease  property.Lease
}

func build(t *testing.T, f *fixture) world {
	t.Helper()
	ctx := context.Background()
	var w world
	var err error
	if w.prop, err = f.svc.CreateProperty(ctx, admin, PropertyInput{Name: "SYNTH Mill Court", Street: "1 Example Way", City: "Testville", Kind: property.Residential}); err != nil {
		t.Fatalf("CreateProperty: %v", err)
	}
	if w.unit, err = f.svc.CreateUnit(ctx, admin, w.prop.ID, UnitInput{Label: "2B", Bedrooms: 2, Bathrooms: 1, MarketRent: payments.Dollars(150000)}); err != nil {
		t.Fatalf("CreateUnit: %v", err)
	}
	if w.r1, err = f.svc.CreateResident(ctx, desk, ResidentInput{FirstName: "SYNTH Ada", LastName: "Example", Email: "synth-ada@example.com", EmailOK: true, Phone: "+12025550101", SMSOK: true}); err != nil {
		t.Fatalf("CreateResident: %v", err)
	}
	if w.r2, err = f.svc.CreateResident(ctx, desk, ResidentInput{FirstName: "SYNTH Bo", LastName: "Example", Email: "synth-bo@example.com"}); err != nil {
		t.Fatalf("CreateResident 2: %v", err)
	}
	if w.lease, err = f.svc.CreateLease(ctx, desk, LeaseInput{UnitID: w.unit.ID, ResidentIDs: []string{w.r1.ID, w.r2.ID},
		Start: date(2026, 9, 15), Rent: payments.Dollars(150000), Deposit: payments.Dollars(150000)}); err != nil {
		t.Fatalf("CreateLease: %v", err)
	}
	if w.lease, err = f.svc.ActivateLease(ctx, desk, w.lease.ID); err != nil {
		t.Fatalf("ActivateLease: %v", err)
	}
	return w
}

func TestNewServiceNeedsDependencies(t *testing.T) {
	if _, err := NewService(nil, policies{}, audit.NewWriter(audit.NewMemoryStore()), fakeproc.New(), &config{}, nil); err == nil {
		t.Error("nil store accepted")
	}
}

func TestPropertiesAndUnits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	// P0: front desk and clinicians may read, only an admin writes.
	if _, err := f.svc.CreateProperty(ctx, desk, PropertyInput{Name: "SYNTH X", Street: "2 Example Way", City: "T", Kind: property.Commercial}); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk created a property: %v", err)
	}
	if list, err := f.svc.ListProperties(ctx, clin); err != nil || len(list) != 1 {
		t.Errorf("clinician list = %d, %v", len(list), err)
	}
	p, units, err := f.svc.GetProperty(ctx, desk, w.prop.ID)
	if err != nil || p.ID != w.prop.ID || len(units) != 1 || units[0].Status != property.Occupied {
		t.Errorf("GetProperty = %+v %+v %v", p, units, err)
	}
	if _, _, err := f.svc.GetProperty(ctx, stray, w.prop.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("other tenant read: %v", err)
	}
	if _, err := f.svc.CreateUnit(ctx, admin, w.prop.ID, UnitInput{Label: "2B"}); code(err) != phiguard.ErrInvalid {
		t.Errorf("duplicate label: %v", err)
	}
	if _, err := f.svc.CreateUnit(ctx, admin, w.prop.ID, UnitInput{Label: "3C", Status: property.Occupied}); code(err) != phiguard.ErrInvalid {
		t.Errorf("unit created occupied: %v", err)
	}
	if _, err := f.svc.UpdateUnit(ctx, admin, w.unit.ID, UnitInput{Label: "2B", Status: property.Offline}); code(err) != phiguard.ErrInvalid {
		t.Errorf("occupied unit taken offline: %v", err)
	}
	if u, err := f.svc.UpdateUnit(ctx, admin, w.unit.ID, UnitInput{Label: "2B-east", Bedrooms: 3, MarketRent: payments.Dollars(160000)}); err != nil || u.Status != property.Occupied || u.Label != "2B-east" {
		t.Errorf("UpdateUnit = %+v %v", u, err)
	}
	if p, err := f.svc.UpdateProperty(ctx, admin, w.prop.ID, PropertyInput{Name: "SYNTH Mill Court", Street: "1 Example Way", City: "Testville", Kind: property.Residential, Archived: true}); err != nil || !p.Archived {
		t.Errorf("archive = %+v %v", p, err)
	}
	if _, err := f.svc.UpdateProperty(ctx, admin, "SYNTH-bad", PropertyInput{}); code(err) != phiguard.ErrNotFound {
		t.Errorf("bad id: %v", err)
	}
	f.cfg.c.Enabled = false
	if _, err := f.svc.CreateProperty(ctx, admin, PropertyInput{Name: "SYNTH Y", Street: "3 Example Way", City: "T", Kind: property.Residential}); err != ErrOff {
		t.Errorf("module off: %v", err)
	}
	if list, err := f.svc.ListProperties(ctx, admin); err != nil || len(list) != 1 {
		t.Errorf("reads while off: %d %v", len(list), err)
	}
	chain(t, f.log)
}

func TestResidentsAreP1(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if _, err := f.svc.GetResident(ctx, clin, w.r1.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician read a resident: %v", err)
	}
	if _, err := f.svc.CreateResident(ctx, clin, ResidentInput{FirstName: "SYNTH", LastName: "X"}); code(err) != phiguard.ErrForbidden {
		t.Errorf("clinician wrote a resident: %v", err)
	}
	r, err := f.svc.GetResident(ctx, desk, w.r1.ID)
	if err != nil || r.Email != w.r1.Email {
		t.Fatalf("GetResident: %+v %v", r, err)
	}
	if _, err := f.svc.CreateResident(ctx, desk, ResidentInput{FirstName: "SYNTH", LastName: "X", SMSOK: true}); code(err) != phiguard.ErrInvalid {
		t.Errorf("sms consent without phone: %v", err)
	}
	if r, err := f.svc.UpdateResident(ctx, desk, w.r2.ID, ResidentInput{FirstName: "SYNTH Bo", LastName: "Sample", Email: "synth-bo@example.com", EmailOK: true}); err != nil || r.LastName != "Sample" || !r.EmailOK {
		t.Errorf("UpdateResident = %+v %v", r, err)
	}
	list, err := f.svc.ListResidents(ctx, admin)
	if err != nil || len(list) != 2 {
		t.Errorf("ListResidents = %d %v", len(list), err)
	}
	ev := chain(t, f.log)
	if !has(ev, ActionResidentRead, OutcomeAllowed) || !has(ev, "authz.deny", "denied") {
		t.Error("resident reads or refusals not audited")
	}
}

func TestLeaseLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if w.lease.DueDay != 1 || w.lease.Status != property.Active {
		t.Errorf("lease = %+v", w.lease)
	}
	// A second lease on the same unit cannot start while the first runs.
	second, err := f.svc.CreateLease(ctx, desk, LeaseInput{UnitID: w.unit.ID, ResidentIDs: []string{w.r2.ID},
		Start: date(2027, 1, 1), Rent: payments.Dollars(155000), Deposit: payments.Dollars(0), DueDay: 5})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if _, err := f.svc.ActivateLease(ctx, desk, second.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("second active lease: %v", err)
	}
	if _, err := f.svc.ActivateLease(ctx, desk, w.lease.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("active lease activated again: %v", err)
	}
	if _, err := f.svc.CreateLease(ctx, desk, LeaseInput{UnitID: w.unit.ID, ResidentIDs: []string{"7e7e7e7e-0000-4000-8000-00000000ffff"},
		Start: date(2027, 1, 1), Rent: payments.Dollars(1), Deposit: payments.Dollars(0), DueDay: 1}); code(err) != phiguard.ErrNotFound {
		t.Errorf("unknown resident: %v", err)
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 1, 1)); code(err) != phiguard.ErrInvalid {
		t.Errorf("ended before it started: %v", err)
	}
	ended, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 12, 31))
	if err != nil || ended.Status != property.Ended {
		t.Fatalf("EndLease: %+v %v", ended, err)
	}
	if u, _ := f.store.GetUnit(ctx, synthTenant, w.unit.ID); u.Status != property.Vacant {
		t.Errorf("unit after end: %s", u.Status)
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, date(2026, 12, 31)); code(err) != phiguard.ErrInvalid {
		t.Errorf("ended twice: %v", err)
	}
	if _, err := f.svc.ActivateLease(ctx, desk, second.ID); err != nil {
		t.Errorf("second lease after the first ended: %v", err)
	}
	if list, err := f.svc.ListLeases(ctx, desk, w.unit.ID); err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Errorf("ListLeases = %d %v", len(list), err)
	}
	if _, err := f.svc.GetLease(ctx, clin, second.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician read a lease: %v", err)
	}
	chain(t, f.log)
}

func TestLedgerPaymentsAndRefunds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.DepositCharge, payments.Dollars(150000), date(2026, 9, 15)); err != nil {
		t.Fatalf("deposit: %v", err)
	}
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.RentCharge, payments.Dollars(150000), date(2026, 12, 1)); code(err) != phiguard.ErrInvalid {
		t.Errorf("rent by hand: %v", err)
	}
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.Adjustment, payments.Dollars(-1000), date(2026, 12, 1)); code(err) != phiguard.ErrForbidden {
		t.Errorf("credit by front desk: %v", err)
	}
	credit, err := f.svc.AddCharge(ctx, admin, w.lease.ID, property.Adjustment, payments.Dollars(-1000), date(2026, 12, 1))
	if err != nil {
		t.Fatalf("credit: %v", err)
	}
	cash, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, ResidentID: w.r1.ID, Amount: payments.Dollars(50000), Method: payments.Cash})
	if err != nil || cash.Status != payments.Succeeded {
		t.Fatalf("cash: %+v %v", cash, err)
	}
	card, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(40000), Method: payments.Card, Token: fakeproc.TokenOK})
	if err != nil || card.Status != payments.Succeeded || card.ProcessorRef == "" {
		t.Fatalf("card: %+v %v", card, err)
	}
	declined, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(100), Method: payments.Card, Token: fakeproc.TokenDecline})
	if err != nil || declined.Status != payments.Failed {
		t.Errorf("decline: %+v %v", declined, err)
	}
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(100), Method: payments.Cash, Token: fakeproc.TokenOK}); code(err) != phiguard.ErrInvalid {
		t.Errorf("token on cash: %v", err)
	}
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, ResidentID: synthAdmin, Amount: payments.Dollars(100), Method: payments.Cash}); code(err) != phiguard.ErrInvalid {
		t.Errorf("payer not on the lease: %v", err)
	}
	f.cfg.c.TakeCards = false
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(100), Method: payments.Card, Token: fakeproc.TokenOK}); code(err) != phiguard.ErrInvalid {
		t.Errorf("card with cards off: %v", err)
	}
	led, err := f.svc.LeaseLedger(ctx, desk, w.lease.ID)
	if err != nil || len(led.Charges) != 2 || len(led.Payments) != 3 || led.Balance != payments.Dollars(150000-1000-50000-40000) {
		t.Fatalf("ledger = %+v %v", led, err)
	}
	if _, err := f.svc.Refund(ctx, desk, card.ID, payments.Dollars(100)); code(err) != phiguard.ErrForbidden {
		t.Errorf("refund by desk: %v", err)
	}
	if _, err := f.svc.Refund(ctx, admin, card.ID, payments.Dollars(40001)); code(err) != phiguard.ErrInvalid {
		t.Errorf("refund too large: %v", err)
	}
	if p, err := f.svc.Refund(ctx, admin, card.ID, payments.Dollars(10000)); err != nil || p.Status != payments.PartlyRefunded {
		t.Errorf("partial refund: %+v %v", p, err)
	}
	if p, err := f.svc.Refund(ctx, admin, cash.ID, payments.Dollars(50000)); err != nil || p.Status != payments.Refunded {
		t.Errorf("cash refund: %+v %v", p, err)
	}
	if err := f.svc.VoidCharge(ctx, desk, credit.ID); code(err) != phiguard.ErrForbidden {
		t.Errorf("void by desk: %v", err)
	}
	if err := f.svc.VoidCharge(ctx, admin, credit.ID); err != nil {
		t.Errorf("void: %v", err)
	}
	if err := f.svc.VoidCharge(ctx, admin, credit.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("void twice: %v", err)
	}
	led, _ = f.svc.LeaseLedger(ctx, admin, w.lease.ID)
	if led.Balance != payments.Dollars(150000-30000) {
		t.Errorf("balance after refunds and void = %v", led.Balance)
	}
	if _, err := f.svc.LeaseLedger(ctx, clin, w.lease.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician read a ledger: %v", err)
	}
	// The processor never received anything but the token, amount, key and
	// the payment id.
	ev := chain(t, f.log)
	if !has(ev, ActionPaymentTake, OutcomeFailed) || !has(ev, ActionPaymentRefund, OutcomeAllowed) {
		t.Error("payment outcomes not audited")
	}
}

func TestUnknownCardOutcomeStaysPending(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	p, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(100), Method: payments.Card, Token: fakeproc.TokenError})
	if err != ErrInternal || p.Status != payments.Pending {
		t.Errorf("unknown outcome = %+v %v", p, err)
	}
	if got, _ := f.store.GetPayment(ctx, synthTenant, p.ID); got.Status != payments.Pending {
		t.Errorf("stored as %s", got.Status)
	}
}

func TestMaintenanceRequests(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, ResidentID: w.r1.ID, Category: property.Plumbing,
		Priority: property.Urgent, Summary: "SYNTH leak under the sink"})
	if err != nil {
		t.Fatalf("OpenRequest: %v", err)
	}
	if r.Status != property.Pending {
		t.Fatalf("new request is %s, want pending", r.Status)
	}
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Open}); code(err) != phiguard.ErrInvalid {
		t.Errorf("approved by a move: %v", err)
	}
	f.store.AddStaff(synthTenant, synthDesk)
	if _, err := f.svc.ApproveRequest(ctx, desk, r.ID, Assignee{UserID: synthDesk}); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk approved: %v", err)
	}
	r, err = f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthDesk})
	if err != nil || r.Status != property.Open || r.AssigneeUserID != synthDesk {
		t.Fatalf("approve: %+v %v", r, err)
	}
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Scheduled}); code(err) != phiguard.ErrInvalid {
		t.Errorf("scheduled without a time: %v", err)
	}
	r, err = f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Scheduled, ScheduledFor: synthNow.Add(24 * time.Hour)})
	if err != nil || r.ScheduledFor == nil {
		t.Fatalf("schedule: %+v %v", r, err)
	}
	note := "SYNTH washer replaced"
	r, err = f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Done, Details: &note})
	if err != nil || r.ClosedAt == nil || r.ScheduledFor != nil || r.Details != note {
		t.Fatalf("done: %+v %v", r, err)
	}
	if _, err := f.svc.MoveRequest(ctx, desk, r.ID, RequestMove{To: property.Open}); code(err) != phiguard.ErrInvalid {
		t.Errorf("reopened: %v", err)
	}
	if open, err := f.svc.ListRequests(ctx, desk, true); err != nil || len(open) != 0 {
		t.Errorf("open = %d %v", len(open), err)
	}
	if all, err := f.svc.ListRequests(ctx, desk, false); err != nil || len(all) != 1 {
		t.Errorf("all = %d %v", len(all), err)
	}
	if _, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: synthAdmin, Category: property.Pest, Priority: property.Low, Summary: "SYNTH"}); code(err) != phiguard.ErrNotFound {
		t.Errorf("unknown unit: %v", err)
	}
	if _, err := f.svc.GetRequest(ctx, clin, r.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician read a request: %v", err)
	}
	chain(t, f.log)
}

func TestDocuments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	body := []byte("SYNTH lease text")
	d, err := f.svc.AddDocument(ctx, desk, DocumentInput{OwnerType: property.OwnerLease, OwnerID: w.lease.ID, Title: "SYNTH lease",
		Kind: property.LeaseDoc, ContentType: "text/plain", Content: body})
	if err != nil || d.Size != int64(len(body)) {
		t.Fatalf("AddDocument: %+v %v", d, err)
	}
	got, b, err := f.svc.GetDocument(ctx, desk, d.ID)
	if err != nil || string(b) != string(body) || got.SHA256 != d.SHA256 {
		t.Fatalf("GetDocument: %v", err)
	}
	if _, err := f.svc.AddDocument(ctx, desk, DocumentInput{OwnerType: property.OwnerLease, OwnerID: w.lease.ID, Title: "SYNTH",
		Kind: property.OtherDoc, ContentType: "application/x-msdownload", Content: body}); code(err) != phiguard.ErrInvalid {
		t.Errorf("executable accepted: %v", err)
	}
	if _, err := f.svc.AddDocument(ctx, desk, DocumentInput{OwnerType: property.OwnerLease, OwnerID: w.lease.ID, Title: "SYNTH",
		Kind: property.OtherDoc, ContentType: "text/plain", Content: make([]byte, property.MaxDocumentBytes+1)}); code(err) != phiguard.ErrInvalid {
		t.Errorf("oversize accepted: %v", err)
	}
	if _, err := f.svc.AddDocument(ctx, desk, DocumentInput{OwnerType: property.OwnerResident, OwnerID: synthAdmin, Title: "SYNTH",
		Kind: property.OtherDoc, ContentType: "text/plain", Content: body}); code(err) != phiguard.ErrNotFound {
		t.Errorf("unknown owner: %v", err)
	}
	if list, err := f.svc.ListDocuments(ctx, desk, property.OwnerLease, w.lease.ID); err != nil || len(list) != 1 {
		t.Errorf("ListDocuments = %d %v", len(list), err)
	}
	// Bytes changed under the store are refused, not served.
	f.store.mu.Lock()
	f.store.content[d.ID][0] ^= 1
	f.store.mu.Unlock()
	if _, _, err := f.svc.GetDocument(ctx, desk, d.ID); err != ErrInternal {
		t.Errorf("tampered bytes served: %v", err)
	}
	chain(t, f.log)
}

func TestRentJob(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f) // starts 2026-09-15, due on the 1st
	job := authz.SystemJob{Name: "property_rent"}
	f.cfg.c.LateFee, f.cfg.c.GraceDays = payments.Dollars(5000), 5
	run, err := f.svc.PostRent(ctx, job, synthTenant, date(2026, 12, 3))
	if err != nil || run.Rent != 2 || run.LateFees != 0 {
		t.Fatalf("first run = %+v %v", run, err)
	}
	run, err = f.svc.PostRent(ctx, job, synthTenant, date(2026, 12, 3))
	if err != nil || run.Rent != 0 {
		t.Errorf("second run = %+v %v", run, err)
	}
	run, err = f.svc.PostRent(ctx, job, synthTenant, date(2026, 12, 7))
	if err != nil || run.LateFees != 1 {
		t.Errorf("late run = %+v %v", run, err)
	}
	if run, _ = f.svc.PostRent(ctx, job, synthTenant, date(2026, 12, 20)); run.LateFees != 0 {
		t.Error("a second late fee in the month")
	}
	led, _ := f.svc.LeaseLedger(ctx, admin, w.lease.ID)
	if led.Balance != payments.Dollars(2*150000+5000) {
		t.Errorf("balance = %v", led.Balance)
	}
	// Paid up: no late fee next month.
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{LeaseID: w.lease.ID, Amount: payments.Dollars(2*150000 + 5000 + 150000), Method: payments.Check}); err != nil {
		t.Fatal(err)
	}
	if run, _ = f.svc.PostRent(ctx, job, synthTenant, date(2027, 1, 10)); run.Rent != 1 || run.LateFees != 0 {
		t.Errorf("paid-up run = %+v", run)
	}
	if _, err := f.svc.PostRent(ctx, authz.SystemJob{}, synthTenant, synthNow); err != ErrInvalid {
		t.Errorf("job with no name: %v", err)
	}
	f.cfg.c.Enabled = false
	if run, err := f.svc.PostRent(ctx, job, synthTenant, date(2027, 2, 10)); err != nil || run.Rent != 0 {
		t.Errorf("module off = %+v %v", run, err)
	}
	for _, e := range chain(t, f.log) {
		if e.Action == ActionRentPost && (e.ActorUserID != "" || e.Source != "system:property_rent") {
			t.Errorf("job event %+v", e)
		}
	}
}
