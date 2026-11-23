// Package storetest is the contract every claimstore.Store must meet, run
// against the in-memory store with no database and against the PostgreSQL
// store when NEWMILL_TEST_DB_DSN is set. Every record it writes is synthetic.
package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimstore"
)

// Fixed ids the contract writes under each tenant. The PostgreSQL store needs
// globally unique primary keys, so each tenant gets its own.
func ids(tenant string) (payer, coverage, claim, claim2, remit string) {
	if tenant == "" {
		return
	}
	suffix := tenant[len(tenant)-4:]
	return "5e100000-0000-4000-8000-00000000" + suffix,
		"5e200000-0000-4000-8000-00000000" + suffix,
		"5e300000-0000-4000-8000-00000000" + suffix,
		"5e400000-0000-4000-8000-00000000" + suffix,
		"5e500000-0000-4000-8000-00000000" + suffix
}

func payer(tenant string) claims.Payer {
	p := claimfixtures.Payer()
	p.ID, _, _, _, _ = ids(tenant)
	p.TenantID = tenant
	return p
}

func claim(tenant string) claims.Claim {
	c := claimfixtures.Claim()
	c.TenantID = tenant
	c.PayerRef, _, c.ID, _, _ = ids(tenant)
	c.CreatedAt = time.Date(2026, 11, 3, 15, 4, 5, 0, time.UTC)
	c.UpdatedAt = c.CreatedAt
	return c
}

// Run checks s. tenantA and tenantB are two distinct tenants that exist in
// the store's database, with different last four hex digits.
func Run(t *testing.T, s claimstore.Store, tenantA, tenantB string) {
	ctx := context.Background()
	pA, pB := payer(tenantA), payer(tenantB)
	for _, p := range []claims.Payer{pA, pB} {
		if err := s.PutPayer(ctx, p); err != nil {
			t.Fatalf("PutPayer: %v", err)
		}
	}
	pA.Name = "SYNTH HEALTH PLAN RENAMED"
	if err := s.PutPayer(ctx, pA); err != nil {
		t.Fatalf("PutPayer replace: %v", err)
	}
	if got, ok, err := s.GetPayer(ctx, tenantA, pA.ID); err != nil || !ok || got != pA {
		t.Fatalf("GetPayer = %+v %v %v", got, ok, err)
	}
	if _, ok, _ := s.GetPayer(ctx, tenantB, pA.ID); ok {
		t.Fatal("payer visible to another tenant")
	}
	if list, err := s.ListPayers(ctx, tenantA); err != nil || len(list) != 1 || list[0] != pA {
		t.Fatalf("ListPayers = %+v %v", list, err)
	}
	if list, err := s.ListPayers(ctx, "5e1f0000-0000-4000-8000-0000000000ff"); err != nil || len(list) != 0 {
		t.Fatalf("ListPayers of an empty tenant = %d %v", len(list), err)
	}
	dup := pA
	dup.ID = "5e1f0000-0000-4000-8000-000000000001"
	if err := s.PutPayer(ctx, dup); !errors.Is(err, claimstore.ErrConflict) {
		t.Fatalf("duplicate payer id: %v", err)
	}
	bad := pA
	bad.Synthetic = false
	if err := s.PutPayer(ctx, bad); err == nil {
		t.Fatal("non-synthetic payer written")
	}

	// Coverage.
	_, covID, _, _, _ := ids(tenantA)
	cov := claimfixtures.Coverage()
	cov.ID, cov.TenantID, cov.PayerRef = covID, tenantA, pA.ID
	end := claimfixtures.Date(2026, 12, 31)
	cov.EffectiveTo = &end
	if err := s.PutCoverage(ctx, cov); err != nil {
		t.Fatalf("PutCoverage: %v", err)
	}
	got, err := s.ListCoverage(ctx, tenantA, cov.ClientRef)
	if err != nil || len(got) != 1 || got[0].MemberID != cov.MemberID || got[0].EffectiveTo == nil ||
		!got[0].EffectiveTo.Equal(end) || !got[0].EffectiveFrom.Equal(cov.EffectiveFrom) {
		t.Fatalf("ListCoverage = %+v, %v", got, err)
	}
	if got, _ := s.ListCoverage(ctx, tenantB, cov.ClientRef); len(got) != 0 {
		t.Fatal("coverage visible to another tenant")
	}
	orphan := cov
	orphan.ID = "5e2f0000-0000-4000-8000-000000000001"
	orphan.PayerRef = pB.ID
	if err := s.PutCoverage(ctx, orphan); !errors.Is(err, claimstore.ErrNotFound) {
		t.Fatalf("coverage with another tenant's payer: %v", err)
	}

	// A dependent's coverage carries the subscriber, and it round-trips.
	dep := claimfixtures.DependentCoverage()
	dep.ID = "5e600000-0000-4000-8000-00000000" + tenantA[len(tenantA)-4:]
	dep.TenantID, dep.PayerRef = tenantA, pA.ID
	if err := s.PutCoverage(ctx, dep); err != nil {
		t.Fatalf("PutCoverage dependent: %v", err)
	}
	findCov := func(id string) claims.Coverage {
		t.Helper()
		list, err := s.ListCoverage(ctx, tenantA, dep.ClientRef)
		if err != nil {
			t.Fatalf("ListCoverage: %v", err)
		}
		for _, c := range list {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("coverage %s not listed", id)
		return claims.Coverage{}
	}
	if got := findCov(dep.ID); got.Subscriber == nil || !reflect.DeepEqual(*got.Subscriber, *dep.Subscriber) {
		t.Fatalf("dependent subscriber = %+v", got.Subscriber)
	}
	if got := findCov(cov.ID); got.Subscriber != nil {
		t.Fatal("self coverage has a subscriber")
	}
	// Optional parts left empty come back empty; the store keeps its own copy.
	min := dep
	sub := *dep.Subscriber
	sub.Middle, sub.Suffix, sub.Address.Line2, sub.DateOfBirth = "", "", "", time.Time{}
	min.Subscriber = &sub
	if err := s.PutCoverage(ctx, min); err != nil {
		t.Fatalf("PutCoverage minimal subscriber: %v", err)
	}
	sub.Family = "SYNTHCHANGED"
	if got := findCov(dep.ID); got.Subscriber == nil || got.Subscriber.Family != dep.Subscriber.Family ||
		got.Subscriber.Middle != "" || got.Subscriber.Suffix != "" || got.Subscriber.Address.Line2 != "" ||
		!got.Subscriber.DateOfBirth.IsZero() {
		t.Fatalf("minimal subscriber = %+v", got.Subscriber)
	}
	// The rule holds at the store: no subscriber on a dependent, none on self.
	noSub := dep
	noSub.Subscriber = nil
	if err := s.PutCoverage(ctx, noSub); !errors.Is(err, claims.ErrInvalid) {
		t.Fatalf("dependent without subscriber: %v", err)
	}
	selfSub := cov
	selfSub.Subscriber = dep.Subscriber
	if err := s.PutCoverage(ctx, selfSub); !errors.Is(err, claims.ErrInvalid) {
		t.Fatalf("self with subscriber: %v", err)
	}
	// Changing a dependent's coverage to self clears the block.
	toSelf := dep
	toSelf.Relationship, toSelf.Subscriber = claims.RelationshipSelf, nil
	if err := s.PutCoverage(ctx, toSelf); err != nil {
		t.Fatalf("PutCoverage to self: %v", err)
	}
	if got := findCov(dep.ID); got.Subscriber != nil || got.Relationship != claims.RelationshipSelf {
		t.Fatalf("to self = %+v", got)
	}
	if got, _ := s.ListCoverage(ctx, tenantB, dep.ClientRef); len(got) != 0 {
		t.Fatal("dependent coverage visible to another tenant")
	}

	// Claims.
	c := claim(tenantA)
	if err := s.InsertClaim(ctx, c); err != nil {
		t.Fatalf("InsertClaim: %v", err)
	}
	if err := s.InsertClaim(ctx, c); !errors.Is(err, claimstore.ErrConflict) {
		t.Fatalf("second insert: %v", err)
	}
	read, ok, err := s.GetClaim(ctx, tenantA, c.ID)
	if err != nil || !ok {
		t.Fatalf("GetClaim: %v %v", ok, err)
	}
	if !sameClaim(read, c) {
		t.Fatalf("GetClaim =\n%+v\nwant\n%+v", read, c)
	}
	if _, ok, _ := s.GetClaim(ctx, tenantB, c.ID); ok {
		t.Fatal("claim visible to another tenant")
	}
	if byPCN, ok, _ := s.ClaimByControlNumber(ctx, tenantA, claims.PatientControlNumber(c.ID)); !ok || byPCN.ID != c.ID {
		t.Fatal("ClaimByControlNumber")
	}
	if _, ok, _ := s.ClaimByControlNumber(ctx, tenantB, claims.PatientControlNumber(c.ID)); ok {
		t.Fatal("control number visible to another tenant")
	}

	// Edit the draft: one line fewer, one diagnosis fewer.
	edit := c.Clone()
	edit.Lines = edit.Lines[:1]
	edit.Lines[0].DiagPointers = []int{1}
	edit.Diagnoses = edit.Diagnoses[:1]
	edit.TotalCents = edit.Total()
	edit.UpdatedAt = c.UpdatedAt.Add(time.Hour)
	if ok, err := s.UpdateDraft(ctx, edit); err != nil || !ok {
		t.Fatalf("UpdateDraft = %v %v", ok, err)
	}
	read, _, _ = s.GetClaim(ctx, tenantA, c.ID)
	if !sameClaim(read, edit) {
		t.Fatalf("after UpdateDraft =\n%+v\nwant\n%+v", read, edit)
	}
	cross := edit.Clone()
	cross.TenantID = tenantB
	if ok, _ := s.UpdateDraft(ctx, cross); ok {
		t.Fatal("UpdateDraft crossed tenants")
	}

	// Status compare-and-set.
	at := c.UpdatedAt.Add(2 * time.Hour)
	if ok, err := s.SetStatus(ctx, tenantA, c.ID, claims.StatusDraft, claims.StatusReady, at); err != nil || !ok {
		t.Fatalf("SetStatus = %v %v", ok, err)
	}
	if ok, _ := s.SetStatus(ctx, tenantA, c.ID, claims.StatusDraft, claims.StatusReady, at); ok {
		t.Fatal("SetStatus from a stale status")
	}
	if ok, _ := s.SetStatus(ctx, tenantB, c.ID, claims.StatusReady, claims.StatusSubmitted, at); ok {
		t.Fatal("SetStatus crossed tenants")
	}
	if ok, _ := s.UpdateDraft(ctx, edit); ok {
		t.Fatal("UpdateDraft changed a ready claim")
	}
	read, _, _ = s.GetClaim(ctx, tenantA, c.ID)
	if read.Status != claims.StatusReady || !read.UpdatedAt.Equal(at) {
		t.Fatalf("status = %q at %v", read.Status, read.UpdatedAt)
	}

	// A second claim for the same client lists after the first.
	_, _, _, id2, _ := ids(tenantA)
	c2 := claim(tenantA)
	c2.ID = id2
	c2.CreatedAt = c.CreatedAt.Add(time.Minute)
	c2.UpdatedAt = c2.CreatedAt
	if err := s.InsertClaim(ctx, c2); err != nil {
		t.Fatalf("InsertClaim 2: %v", err)
	}
	list, err := s.ListClaims(ctx, tenantA, c.ClientRef)
	if err != nil || len(list) != 2 || list[0].ID != c.ID || list[1].ID != c2.ID || len(list[1].Lines) != 2 {
		t.Fatalf("ListClaims = %d, %v", len(list), err)
	}
	if list, _ := s.ListClaims(ctx, tenantB, c.ClientRef); len(list) != 0 {
		t.Fatal("claims listed for another tenant")
	}

	// Submissions.
	if err := s.RecordSubmission(ctx, tenantA, c.ID, "SYNTHSUB000001", "0001", claims.ClearinghouseFake, at); err != nil {
		t.Fatalf("RecordSubmission: %v", err)
	}
	if err := s.RecordSubmission(ctx, tenantA, c2.ID, "SYNTHSUB000001", "0001", claims.ClearinghouseFake, at); !errors.Is(err, claimstore.ErrConflict) {
		t.Fatalf("same set twice: %v", err)
	}
	if id, ok, err := s.ClaimBySubmission(ctx, tenantA, "SYNTHSUB000001", "0001"); err != nil || !ok || id != c.ID {
		t.Fatalf("ClaimBySubmission = %q %v %v", id, ok, err)
	}
	if _, ok, _ := s.ClaimBySubmission(ctx, tenantB, "SYNTHSUB000001", "0001"); ok {
		t.Fatal("submission visible to another tenant")
	}

	// Remittances.
	_, _, _, _, remitID := ids(tenantA)
	r := claims.Remittance{
		ID: remitID, TenantID: tenantA, ClaimRef: c.ID, PayerClaimControlNumber: "SYNTHPCN000001", StatusCode: "1",
		ChargeCents: 15000, PaidCents: 12000, PatientRespCents: 3000,
		Adjustments: []claims.Adjustment{},
		Lines: []claims.LinePayment{{LineNumber: 1, Code: "90837", Modifiers: []string{"95"}, ChargeCents: 15000, PaidCents: 12000, Units: 1,
			Adjustments: []claims.Adjustment{{Group: claims.GroupPatientResp, Reason: "1", AmountCents: 3000}}}},
		ReceivedAt: at, Synthetic: true,
	}
	if err := s.InsertRemittance(ctx, r); err != nil {
		t.Fatalf("InsertRemittance: %v", err)
	}
	if err := s.InsertRemittance(ctx, r); !errors.Is(err, claimstore.ErrConflict) {
		t.Fatalf("second remittance with one id: %v", err)
	}
	rs, err := s.ListRemittances(ctx, tenantA, c.ID)
	if err != nil || len(rs) != 1 || rs[0].PaidCents != 12000 || len(rs[0].Lines) != 1 ||
		rs[0].Lines[0].Adjustments[0].Reason != "1" || rs[0].Lines[0].Modifiers[0] != "95" || !rs[0].ReceivedAt.Equal(at) {
		t.Fatalf("ListRemittances = %+v, %v", rs, err)
	}
	if rs, _ := s.ListRemittances(ctx, tenantB, c.ID); len(rs) != 0 {
		t.Fatal("remittance visible to another tenant")
	}
	r.ID = "5e5f0000-0000-4000-8000-000000000001"
	r.TenantID = tenantB
	if err := s.InsertRemittance(ctx, r); !errors.Is(err, claimstore.ErrNotFound) {
		t.Fatalf("remittance for another tenant's claim: %v", err)
	}
	runInbox(t, s, tenantA, tenantB)
}

// sameClaim compares two claims, with times compared as instants.
func sameClaim(a, b claims.Claim) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) || !a.UpdatedAt.Equal(b.UpdatedAt) {
		return false
	}
	a.CreatedAt, a.UpdatedAt, b.CreatedAt, b.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if len(a.Lines) != len(b.Lines) || len(a.Diagnoses) != len(b.Diagnoses) {
		return false
	}
	for i := range a.Diagnoses {
		if a.Diagnoses[i] != b.Diagnoses[i] {
			return false
		}
	}
	for i := range a.Lines {
		x, y := a.Lines[i], b.Lines[i]
		if !x.ServiceDate.Equal(y.ServiceDate) || x.Code != y.Code || x.Units != y.Units || x.ChargeCents != y.ChargeCents ||
			x.PlaceOfService != y.PlaceOfService || len(x.Modifiers) != len(y.Modifiers) || len(x.DiagPointers) != len(y.DiagPointers) {
			return false
		}
		for j := range x.Modifiers {
			if x.Modifiers[j] != y.Modifiers[j] {
				return false
			}
		}
		for j := range x.DiagPointers {
			if x.DiagPointers[j] != y.DiagPointers[j] {
				return false
			}
		}
	}
	a.Lines, b.Lines, a.Diagnoses, b.Diagnoses = nil, nil, nil, nil
	return reflect.DeepEqual(a, b)
}
