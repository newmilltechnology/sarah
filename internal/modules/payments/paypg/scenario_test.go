package paypg

import (
	"context"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/payments/paysvc"
	"newmill-platform/internal/modules/payments/processor/fakeproc"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/switches"
)

type noTeam struct{}

func (noTeam) OnCareTeam(tenantID, clinicianID, clientRef string) bool { return false }

type policies struct{}

func (policies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	return authz.Policy{Tenant: switches.Tenant{ID: tenantID, HIPAACovered: true, Switches: switches.Defaults()}, CareTeam: noTeam{}}, nil
}

type onConfig struct{}

func (onConfig) Config(ctx context.Context, tenantID string) (payments.Config, error) {
	return payments.Config{Enabled: true, ChargeAttended: true, LateCancelFee: payments.Dollars(4000), NoShowFee: payments.Dollars(7500)}, nil
}

type flatPrice struct{}

func (flatPrice) SessionPrice(ctx context.Context, tenantID, typeID string) (payments.Money, bool, error) {
	return payments.Dollars(16000), true, nil
}

func runServiceScenario(ctx context.Context, t *testing.T, e env) {
	t.Helper()
	log := audit.NewMemoryStore()
	svc, err := paysvc.NewService(e.store, policies{}, audit.NewWriter(log), fakeproc.New(), onConfig{}, flatPrice{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	admin := authz.Actor{TenantID: e.tenantA, UserID: e.userA, Role: authz.RoleAdmin, MFAVerified: true}
	client, appt := uuid(t), uuid(t)
	out := payments.AppointmentOutcome{TenantID: e.tenantA, AppointmentID: appt, ClientRef: client, TypeID: uuid(t),
		Status: scheduling.Attended, At: synthAt, Synthetic: true}
	if _, ok, err := svc.RecordOutcome(ctx, out); !ok || err != nil {
		t.Fatalf("RecordOutcome = %v, %v", ok, err)
	}
	if _, ok, err := svc.RecordOutcome(ctx, out); ok || err != nil {
		t.Errorf("repeat RecordOutcome = %v, %v; want nothing added", ok, err)
	}
	p, err := svc.TakePayment(ctx, admin, paysvc.PaymentInput{ClientID: client, AppointmentRef: appt,
		Amount: payments.Dollars(16000), Method: payments.Card, Token: fakeproc.TokenOK})
	if err != nil || p.Status != payments.Succeeded {
		t.Fatalf("TakePayment = %+v, %v", p, err)
	}
	if _, err := svc.Refund(ctx, admin, p.ID, payments.Dollars(16000)); err != nil {
		t.Fatalf("Refund: %v", err)
	}
	l, err := svc.Ledger(ctx, admin, client)
	if err != nil || len(l.Charges) != 1 || len(l.Payments) != 1 || l.Balance != payments.Dollars(16000) {
		t.Fatalf("Ledger = %+v, %v; want one charge, one refunded payment, 160.00 owed", l, err)
	}
	all, _ := log.All(ctx, e.tenantA)
	if ok, bad := audit.Verify(all); !ok || len(all) == 0 {
		t.Errorf("audit chain ok=%v at %d, %d events", ok, bad, len(all))
	}
}
