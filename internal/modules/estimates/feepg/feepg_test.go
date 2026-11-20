package feepg

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
	"newmill-platform/internal/modules/estimates/estapi"
	"newmill-platform/internal/modules/estimates/feesvc"
)

// Synthetic values only.
const (
	codeA = "90837"
	codeB = "90834"
)

func synthNPI(first9 string) string { return first9 + string(estapi.NPICheckDigit(first9)) }

type ids3 struct{ tenantA, tenantB, user, client, typeID, feeID, feeID2 string }

func ev(tenant, objectID string) audit.Event {
	return audit.Event{TenantID: tenant, Action: feesvc.ObjectFee + feesvc.ActChange, ObjectType: feesvc.ObjectFee,
		ObjectID: objectID, Outcome: feesvc.OutcomeAllowed, Source: "test",
		At: time.Date(2026, 11, 20, 19, 0, 0, 0, time.UTC)}
}

// storeContract runs the same checks against any feesvc.Store: the memory
// store here, PostgreSQL in the live test. pending counts a clinic's saved,
// undelivered audit events.
func storeContract(t *testing.T, st feesvc.Store, x ids3, pending func(tenant string) int) {
	t.Helper()
	ctx := context.Background()
	f := estimates.FeeEntry{ID: x.feeID, TenantID: x.tenantA, AppointmentTypeID: x.typeID, Code: codeA,
		Label: "SYNTH individual therapy", PriceCents: 17_000, DefaultUnits: 1, Active: true}
	if err := st.InsertFee(ctx, f, ev(x.tenantA, f.ID)); err != nil {
		t.Fatalf("InsertFee: %v", err)
	}
	if n := pending(x.tenantA); n != 1 {
		t.Fatalf("pending after insert = %d, want 1", n)
	}
	got, err := st.GetFeeByCode(ctx, x.tenantA, codeA)
	if err != nil || got != f {
		t.Fatalf("GetFeeByCode = %+v, %v", got, err)
	}
	got, ok, err := st.GetFeeByAppointmentType(ctx, x.tenantA, x.typeID)
	if err != nil || !ok || got.ID != f.ID {
		t.Fatalf("GetFeeByAppointmentType = %+v, %v, %v", got, ok, err)
	}

	dup := f
	dup.ID, dup.AppointmentTypeID = x.feeID2, ""
	if err := st.InsertFee(ctx, dup, ev(x.tenantA, dup.ID)); !errors.Is(err, feesvc.ErrDuplicateActive) {
		t.Fatalf("second active code: %v", err)
	}
	dup.Code, dup.AppointmentTypeID = codeB, x.typeID
	if err := st.InsertFee(ctx, dup, ev(x.tenantA, dup.ID)); !errors.Is(err, feesvc.ErrDuplicateActive) {
		t.Fatalf("second active appointment type: %v", err)
	}
	if n := pending(x.tenantA); n != 1 {
		t.Fatalf("a refused write left an audit record: pending = %d", n)
	}

	retired := f
	retired.Active = false
	if err := st.UpdateFee(ctx, retired, ev(x.tenantA, f.ID)); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if _, err := st.GetFeeByCode(ctx, x.tenantA, codeA); !errors.Is(err, feesvc.ErrNotFound) {
		t.Fatalf("retired fee still active: %v", err)
	}
	if _, ok, _ := st.GetFeeByAppointmentType(ctx, x.tenantA, x.typeID); ok {
		t.Fatal("retired fee still mapped")
	}
	dup.Code = codeA
	if err := st.InsertFee(ctx, dup, ev(x.tenantA, dup.ID)); err != nil {
		t.Fatalf("new active entry after retiring: %v", err)
	}
	list, err := st.ListFees(ctx, x.tenantA)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListFees = %d entries, %v; want 2 (one retired)", len(list), err)
	}
	unknown := f
	unknown.ID = x.client // a uuid with no fee row
	if err := st.UpdateFee(ctx, unknown, ev(x.tenantA, unknown.ID)); !errors.Is(err, feesvc.ErrNotFound) {
		t.Fatalf("update unknown: %v", err)
	}

	b := estimates.BillingIdentity{TenantID: x.tenantA, LegalName: "SYNTH Counseling LLC", NPI: synthNPI("100000000"),
		TIN: "001234567", AddressLine1: "1 SYNTH Way", City: "Synthtown", State: "HI", Postal: "96813", DefaultPOS: "11"}
	if _, ok, err := st.GetIdentity(ctx, x.tenantA); ok || err != nil {
		t.Fatalf("identity before set: %v %v", ok, err)
	}
	if err := st.PutIdentity(ctx, b, ev(x.tenantA, x.tenantA)); err != nil {
		t.Fatalf("PutIdentity: %v", err)
	}
	b.Phone = "555-0100"
	if err := st.PutIdentity(ctx, b, ev(x.tenantA, x.tenantA)); err != nil {
		t.Fatalf("PutIdentity again: %v", err)
	}
	gb, ok, err := st.GetIdentity(ctx, x.tenantA)
	if err != nil || !ok || gb != b {
		t.Fatalf("GetIdentity = %+v, %v, %v", gb, ok, err)
	}

	c := estimates.ClinicianBilling{TenantID: x.tenantA, UserID: x.user, NPI: synthNPI("100000001"), LicenceType: "LMFT",
		LicenceState: "HI", Taxonomy: "106H00000X"}
	if err := st.PutClinician(ctx, c, ev(x.tenantA, x.user)); err != nil {
		t.Fatalf("PutClinician: %v", err)
	}
	gc, ok, err := st.GetClinician(ctx, x.tenantA, x.user)
	if err != nil || !ok || gc != c {
		t.Fatalf("GetClinician = %+v, %v, %v", gc, ok, err)
	}

	if _, set, err := st.GetSelfPay(ctx, x.tenantA, x.client); set || err != nil {
		t.Fatalf("self-pay before set: %v %v", set, err)
	}
	if err := st.PutSelfPay(ctx, x.tenantA, x.client, false, ev(x.tenantA, x.client)); err != nil {
		t.Fatalf("PutSelfPay: %v", err)
	}
	v, set, err := st.GetSelfPay(ctx, x.tenantA, x.client)
	if err != nil || !set || v {
		t.Fatalf("GetSelfPay = %v, %v, %v", v, set, err)
	}
	if n := pending(x.tenantA); n != 7 {
		t.Fatalf("pending audit records = %d, want 7 (one per saved write)", n)
	}

	// The second clinic sees none of the first's rows.
	if list, err := st.ListFees(ctx, x.tenantB); err != nil || len(list) != 0 {
		t.Fatalf("other clinic ListFees = %d, %v", len(list), err)
	}
	if _, err := st.GetFeeByCode(ctx, x.tenantB, codeA); !errors.Is(err, feesvc.ErrNotFound) {
		t.Fatalf("other clinic GetFeeByCode: %v", err)
	}
	if _, ok, _ := st.GetIdentity(ctx, x.tenantB); ok {
		t.Fatal("other clinic sees the identity")
	}
	if _, ok, _ := st.GetClinician(ctx, x.tenantB, x.user); ok {
		t.Fatal("other clinic sees clinician billing")
	}
	if _, set, _ := st.GetSelfPay(ctx, x.tenantB, x.client); set {
		t.Fatal("other clinic sees the self-pay flag")
	}
	other := f
	other.TenantID = x.tenantB
	if err := st.UpdateFee(ctx, other, ev(x.tenantB, other.ID)); !errors.Is(err, feesvc.ErrNotFound) {
		t.Fatalf("other clinic updated clinic A's fee: %v", err)
	}
}

func TestMemoryStoreContract(t *testing.T) {
	chain := audit.NewMemoryStore()
	outbox := audit.NewMemoryOutbox(chain)
	st := feesvc.NewMemoryStore(outbox)
	x := ids3{
		tenantA: "5b000000-0000-4000-8000-00000000000a", tenantB: "5b000000-0000-4000-8000-00000000000b",
		user: "5b000000-0000-4000-8000-000000000001", client: "5b000000-0000-4000-8000-0000000000c1",
		typeID: "5b000000-0000-4000-8000-0000000000e1", feeID: "5b000000-0000-4000-8000-0000000000f1",
		feeID2: "5b000000-0000-4000-8000-0000000000f2",
	}
	storeContract(t, st, x, func(tenant string) int {
		p, _ := outbox.Pending(context.Background(), tenant, 0)
		return len(p)
	})
}

// A nil pool proves the ids are checked before any query: a query would
// panic.
func TestBadIDsRefusedBeforeQuery(t *testing.T) {
	st := New(nil, true)
	ctx := context.Background()
	good := "5b000000-0000-4000-8000-00000000000a"
	checks := []error{
		func() error { _, err := st.ListFees(ctx, "x"); return err }(),
		func() error { _, err := st.GetFeeByCode(ctx, "x", codeA); return err }(),
		func() error { _, _, err := st.GetFeeByAppointmentType(ctx, good, "x"); return err }(),
		st.InsertFee(ctx, estimates.FeeEntry{TenantID: good, ID: "x"}, audit.Event{}),
		st.UpdateFee(ctx, estimates.FeeEntry{TenantID: good, ID: good, AppointmentTypeID: "x"}, audit.Event{}),
		func() error { _, _, err := st.GetIdentity(ctx, "x"); return err }(),
		st.PutIdentity(ctx, estimates.BillingIdentity{TenantID: "x"}, audit.Event{}),
		func() error { _, _, err := st.GetClinician(ctx, good, "x"); return err }(),
		st.PutClinician(ctx, estimates.ClinicianBilling{TenantID: good, UserID: "x"}, audit.Event{}),
		func() error { _, _, err := st.GetSelfPay(ctx, good, "x"); return err }(),
		st.PutSelfPay(ctx, good, "x", true, audit.Event{}),
	}
	for i, err := range checks {
		if !errors.Is(err, ErrBadID) {
			t.Errorf("check %d: %v, want ErrBadID", i, err)
		}
	}
	// An event for another clinic is refused before any query.
	f := estimates.FeeEntry{TenantID: good, ID: good}
	if err := st.InsertFee(ctx, f, ev("5b000000-0000-4000-8000-00000000000b", good)); err == nil {
		t.Error("event for another clinic accepted")
	}
}
