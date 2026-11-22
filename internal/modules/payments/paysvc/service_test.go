package paysvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

const (
	synthTenant    = "5c5c5c5c-0000-4000-8000-000000000001"
	synthOther     = "5c5c5c5c-0000-4000-8000-000000000002"
	synthAdmin     = "5c5c5c5c-0000-4000-8000-0000000000a1"
	synthDesk      = "5c5c5c5c-0000-4000-8000-0000000000f1"
	synthClinician = "5c5c5c5c-0000-4000-8000-0000000000c1"
	synthOffTeam   = "5c5c5c5c-0000-4000-8000-0000000000c2"
	synthClient    = "5c5c5c5c-0000-4000-8000-0000000000d1"
	synthAppt      = "5c5c5c5c-0000-4000-8000-0000000000e1"
	synthType      = "5c5c5c5c-0000-4000-8000-0000000000b1"
)

var synthNow = time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC)

type team struct{}

func (team) OnCareTeam(tenantID, clinicianID, clientRef string) bool {
	return tenantID == synthTenant && clinicianID == synthClinician && clientRef == synthClient
}

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: team{}}, nil
}

type config struct{ c payments.Config }

func (c *config) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	return c.c, nil
}

type prices struct{}

func (prices) BookingPrice(ctx context.Context, tenantID, typeID string) (payments.Money, bool, error) {
	if typeID == synthType {
		return payments.Dollars(16000), true, nil
	}
	return payments.Money{}, false, nil
}

type fixture struct {
	svc   *Service
	store *MemoryStore
	log   *audit.MemoryStore
	cfg   *config
	proc  *fakeproc.Fake
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{
		store: NewMemoryStore(), log: audit.NewMemoryStore(), proc: fakeproc.New(),
		cfg: &config{payments.Config{Enabled: true, ChargeAttended: true,
			LateCancelFee: payments.Dollars(4000), NoShowFee: payments.Dollars(7500)}},
	}
	var err error
	f.svc, err = NewService(f.store, policies{}, audit.NewWriter(f.log), f.proc, f.cfg, prices{}, func() time.Time { return synthNow })
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

var (
	admin  = actor(synthAdmin, authz.RoleAdmin)
	desk   = actor(synthDesk, authz.RoleFrontDesk)
	clin   = actor(synthClinician, authz.RoleClinician)
	offTem = actor(synthOffTeam, authz.RoleClinician)
)

// chain verifies the tenant's audit chain and that no event holds an
// amount, token or processor reference.
func chain(t *testing.T, log *audit.MemoryStore) []audit.Event {
	t.Helper()
	all, _ := log.All(context.Background(), synthTenant)
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("chain breaks at %d", bad)
	}
	for _, e := range all {
		// The object id is an id and nothing else.
		if e.ObjectID != "" && !ids.IsUUID(e.ObjectID) {
			t.Errorf("audit object id is not a uuid: %+v", e)
		}
		// The rest are fixed words: no digits (so no amount), no token, no
		// processor reference, no currency.
		for _, v := range []string{e.Action, e.ObjectType, e.Outcome, e.Source} {
			if strings.ContainsAny(v, "0123456789") || strings.Contains(v, "SYNTH") || strings.Contains(v, "USD") {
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

func code(err error) phiguard.Code {
	var ce *phiguard.ClientError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func outcome(s payments.BookingStatus) payments.BookingOutcome {
	return payments.BookingOutcome{TenantID: synthTenant, BookingID: synthAppt, CustomerRef: synthClient,
		TypeID: synthType, Status: s, At: synthNow, Synthetic: true}
}

func TestRecordOutcomeOnceOnly(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c, ok, err := f.svc.RecordOutcome(ctx, outcome(payments.Attended))
	if err != nil || !ok || c.Kind != payments.BookingFee || c.Amount != payments.Dollars(16000) {
		t.Fatalf("RecordOutcome = %+v, %v, %v", c, ok, err)
	}
	if _, ok, err := f.svc.RecordOutcome(ctx, outcome(payments.Attended)); ok || err != nil {
		t.Errorf("second RecordOutcome = %v, %v; want nothing added", ok, err)
	}
	if _, ok, _ := f.svc.RecordOutcome(ctx, outcome(payments.Cancelled)); ok {
		t.Error("a timely cancellation was charged")
	}
	if _, ok, _ := f.svc.RecordOutcome(ctx, outcome(payments.NoShow)); !ok {
		t.Error("no-show fee not added")
	}
	f.cfg.c.Enabled = false
	late := outcome(payments.LateCancelled)
	if _, ok, _ := f.svc.RecordOutcome(ctx, late); ok {
		t.Error("charged while payments off")
	}
	bad := late
	bad.CustomerRef = "SYNTH-bad"
	if _, _, err := f.svc.RecordOutcome(ctx, bad); code(err) != phiguard.ErrInvalid {
		t.Errorf("bad outcome err = %v", err)
	}
	if ev := chain(t, f.log); !has(ev, ActionChargeCreate, OutcomeAllowed) {
		t.Error("charge creation not audited")
	}
}

func TestTakeCardPayment(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, _ = f.svc.RecordOutcome(ctx, outcome(payments.Attended))
	p, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, BookingRef: synthAppt,
		Amount: payments.Dollars(16000), Method: payments.Card, Token: fakeproc.TokenOK})
	if err != nil || p.Status != payments.Succeeded || !strings.HasPrefix(p.ProcessorRef, "SYNTH-fake-ch-") {
		t.Fatalf("TakePayment = %+v, %v", p, err)
	}
	reqs := f.proc.Requests()
	if len(reqs) != 1 || reqs[0].Reference != p.ID || reqs[0].IdempotencyKey != p.IdempotencyKey {
		t.Errorf("processor saw %+v", reqs)
	}
	l, err := f.svc.Ledger(ctx, desk, synthClient)
	if err != nil || l.Balance != payments.Dollars(0) || len(l.Charges) != 1 || len(l.Payments) != 1 {
		t.Fatalf("Ledger = %+v, %v", l, err)
	}
	ev := chain(t, f.log)
	if !has(ev, ActionTake, OutcomeSucceeded) || !has(ev, ActionLedgerRead, OutcomeAllowed) {
		t.Error("payment or ledger read not audited")
	}
}

func TestDeclinedAndUnknown(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(500),
		Method: payments.Card, Token: fakeproc.TokenDecline})
	if err != nil || p.Status != payments.Failed {
		t.Fatalf("decline = %+v, %v", p, err)
	}
	q, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(500),
		Method: payments.Card, Token: fakeproc.TokenError})
	if code(err) != phiguard.ErrInternal || q.Status != payments.Pending {
		t.Fatalf("unknown outcome = %+v, %v; want pending and internal", q, err)
	}
	stored, _ := f.store.GetPayment(ctx, synthTenant, q.ID)
	if stored.Status != payments.Pending {
		t.Errorf("stored status %s, want pending", stored.Status)
	}
	l, _ := f.svc.Ledger(ctx, admin, synthClient)
	if l.Balance != payments.Dollars(0) {
		t.Errorf("failed and pending payments counted: %v", l.Balance)
	}
	ev := chain(t, f.log)
	if !has(ev, ActionTake, OutcomeFailed) || !has(ev, ActionTake, OutcomeUnknown) {
		t.Error("decline or unknown outcome not audited")
	}
}

func TestCashAndInputChecks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(2000), Method: payments.Cash})
	if err != nil || p.Status != payments.Succeeded || p.ProcessorRef != "" {
		t.Fatalf("cash = %+v, %v", p, err)
	}
	if len(f.proc.Requests()) != 0 {
		t.Error("cash went to the processor")
	}
	for _, in := range []PaymentInput{
		{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(0), Method: payments.Cash},
		{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(100), Method: "SYNTH"},
		{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(100), Method: payments.Card},
		{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(100), Method: payments.Cash, Token: fakeproc.TokenOK},
		{Party: Party{CustomerID: "SYNTH-bad"}, Amount: payments.Dollars(100), Method: payments.Cash},
	} {
		if _, err := f.svc.TakePayment(ctx, desk, in); code(err) != phiguard.ErrInvalid {
			t.Errorf("%+v: err = %v, want invalid", in, err)
		}
	}
	f.cfg.c.Enabled = false
	if _, err := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(100), Method: payments.Cash}); code(err) != phiguard.ErrForbidden {
		t.Errorf("payment while off: %v", err)
	}
	if _, err := f.svc.Ledger(ctx, desk, synthClient); err != nil {
		t.Errorf("ledger read while off: %v", err)
	}
}

func TestRolesAndCareTeam(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.svc.Ledger(ctx, clin, synthClient); err != nil {
		t.Errorf("clinician on team ledger: %v", err)
	}
	if _, err := f.svc.Ledger(ctx, offTem, synthClient); code(err) != phiguard.ErrNotFound {
		t.Errorf("clinician off team ledger err = %v, want not_found", err)
	}
	noMFA := desk
	noMFA.MFAVerified = false
	if _, err := f.svc.Ledger(ctx, noMFA, synthClient); err == nil {
		t.Error("ledger without MFA allowed")
	}
	other := desk
	other.TenantID = synthOther
	_, _, _ = f.svc.RecordOutcome(ctx, outcome(payments.Attended))
	if l, err := f.svc.Ledger(ctx, other, synthClient); err == nil && (len(l.Charges) != 0 || len(l.Payments) != 0) {
		t.Error("other tenant saw this tenant's ledger")
	}
	if _, err := f.svc.AddAdjustment(ctx, desk, Party{CustomerID: synthClient}, payments.Dollars(-500)); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk adjustment err = %v", err)
	}
	c, err := f.svc.AddAdjustment(ctx, admin, Party{CustomerID: synthClient}, payments.Dollars(-500))
	if err != nil || c.Kind != payments.Adjustment {
		t.Fatalf("admin adjustment = %+v, %v", c, err)
	}
	if _, err := f.svc.AddAdjustment(ctx, admin, Party{CustomerID: synthClient}, payments.Dollars(0)); code(err) != phiguard.ErrInvalid {
		t.Errorf("zero adjustment err = %v", err)
	}
	if err := f.svc.VoidCharge(ctx, desk, c.ID); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk void err = %v", err)
	}
	if err := f.svc.VoidCharge(ctx, admin, c.ID); err != nil {
		t.Errorf("admin void: %v", err)
	}
	if err := f.svc.VoidCharge(ctx, admin, c.ID); code(err) != phiguard.ErrInvalid {
		t.Errorf("second void err = %v", err)
	}
	if err := f.svc.VoidCharge(ctx, admin, synthAppt); code(err) != phiguard.ErrNotFound {
		t.Errorf("void of unknown err = %v", err)
	}
	ev := chain(t, f.log)
	if !has(ev, ActionChargeVoid, OutcomeDenied) || !has(ev, ActionChargeVoid, OutcomeAllowed) {
		t.Error("void decisions not audited")
	}
}

func TestRefunds(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	card, _ := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(10000), Method: payments.Card, Token: fakeproc.TokenOK})
	if _, err := f.svc.Refund(ctx, desk, card.ID, payments.Dollars(100)); code(err) != phiguard.ErrForbidden {
		t.Errorf("desk refund err = %v", err)
	}
	p, err := f.svc.Refund(ctx, admin, card.ID, payments.Dollars(4000))
	if err != nil || p.Status != payments.PartlyRefunded || p.Refunded != payments.Dollars(4000) {
		t.Fatalf("partial refund = %+v, %v", p, err)
	}
	if _, err := f.svc.Refund(ctx, admin, card.ID, payments.Dollars(6001)); code(err) != phiguard.ErrInvalid {
		t.Errorf("over-refund err = %v", err)
	}
	p, err = f.svc.Refund(ctx, admin, card.ID, payments.Dollars(6000))
	if err != nil || p.Status != payments.Refunded {
		t.Fatalf("rest refund = %+v, %v", p, err)
	}
	if _, err := f.svc.Refund(ctx, admin, card.ID, payments.Dollars(1)); code(err) != phiguard.ErrInvalid {
		t.Errorf("refund of refunded err = %v", err)
	}
	cash, _ := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(500), Method: payments.Cash})
	if p, err := f.svc.Refund(ctx, admin, cash.ID, payments.Dollars(500)); err != nil || p.Status != payments.Refunded {
		t.Errorf("cash refund = %+v, %v", p, err)
	}
	declined, _ := f.svc.TakePayment(ctx, desk, PaymentInput{Party: Party{CustomerID: synthClient}, Amount: payments.Dollars(500), Method: payments.Card, Token: fakeproc.TokenDecline})
	if _, err := f.svc.Refund(ctx, admin, declined.ID, payments.Dollars(1)); code(err) != phiguard.ErrInvalid {
		t.Errorf("refund of declined err = %v", err)
	}
	l, _ := f.svc.Ledger(ctx, admin, synthClient)
	if l.Balance != payments.Dollars(0) {
		t.Errorf("balance after full refunds = %v", l.Balance)
	}
	if !has(chain(t, f.log), ActionRefund, OutcomeAllowed) {
		t.Error("refund not audited")
	}
}

func TestNewServiceNeedsEverything(t *testing.T) {
	f := newFixture(t)
	if _, err := NewService(nil, policies{}, audit.NewWriter(f.log), f.proc, f.cfg, prices{}, nil); err == nil {
		t.Error("nil store accepted")
	}
	if _, err := NewService(f.store, policies{}, audit.NewWriter(f.log), nil, f.cfg, prices{}, nil); err == nil {
		t.Error("nil processor accepted")
	}
}
