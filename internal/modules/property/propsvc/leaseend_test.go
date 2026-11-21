package propsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

var eraseJob = authz.SystemJob{Name: EraseJobName}

// failingEraser refuses every file, as a blob store that is down would.
type failingEraser struct{}

func (failingEraser) Erase(context.Context, authz.SystemJob, string, string) error {
	return errors.New("down")
}

// A lease that ends owing goes to Arrears and holds the erasure until it
// is written off; then, keep-for-N-days after the end, both residents'
// personal data, their documents, the lease's documents and the photos of
// their requests are erased, and the ledger stays, nameless.
func TestLeaseEndArrearsAndErase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	up := uploadsFor(t, f)
	f.store.AddStaff(synthTenant, synthTech)
	tech := actor(synthTech, authz.RoleMaintenanceTech)

	doc := func(owner property.OwnerType, id, title string) property.Document {
		t.Helper()
		d, err := f.svc.AddDocument(ctx, admin, DocumentInput{OwnerType: owner, OwnerID: id, Title: title, Kind: property.LeaseDoc,
			ContentType: "text/plain", Content: []byte("SYNTH signed by " + title)})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	resDoc := doc(property.OwnerResident, w.r1.ID, "SYNTH Ada ID")
	leaseDoc := doc(property.OwnerLease, w.lease.ID, "SYNTH lease Ada and Bo")
	unitDoc := doc(property.OwnerUnit, w.unit.ID, "SYNTH unit inspection")

	r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, ResidentID: w.r1.ID, Category: property.Plumbing,
		Priority: property.Normal, Summary: "SYNTH drip", Details: "SYNTH Ada says call her cell"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.StartMedia(ctx, tech, r.ID, MediaInput{Kind: property.Photo, Phase: property.Before})
	if err != nil {
		t.Fatal(err)
	}
	file, err := send(ctx, up, tech, KindRequestPhoto, m.ID, "image/jpeg", synthJPEG)
	if err != nil {
		t.Fatal(err)
	}

	// The lease ends owing a fee.
	end := date(2026, 11, 1)
	if _, err := f.svc.AddCharge(ctx, desk, w.lease.ID, property.OtherFee, payments.Dollars(10000), end); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, end); err != nil {
		t.Fatal(err)
	}
	ar, err := f.svc.Arrears(ctx, admin)
	if err != nil || len(ar) != 1 || ar[0].Lease.ID != w.lease.ID || ar[0].Balance.Cents <= 0 {
		t.Fatalf("arrears %+v %v", ar, err)
	}
	if _, err := f.svc.Arrears(ctx, desk); err == nil {
		t.Error("front desk read Arrears")
	}
	late := end.AddDate(1, 0, 0)
	if run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, late, up); err != nil || run.Residents != 0 {
		t.Fatalf("erased while owing: %+v %v", run, err)
	}

	// Written off: off the list, once.
	if _, err := f.svc.WriteOff(ctx, desk, w.lease.ID, end); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk wrote off: %v", err)
	}
	c, err := f.svc.WriteOff(ctx, admin, w.lease.ID, end)
	if err != nil || c.Kind != property.Adjustment || c.Amount.Cents != -ar[0].Balance.Cents {
		t.Fatalf("write off %+v %v", c, err)
	}
	if ar, _ := f.svc.Arrears(ctx, admin); len(ar) != 0 {
		t.Errorf("still in arrears: %+v", ar)
	}
	if _, err := f.svc.WriteOff(ctx, admin, w.lease.ID, end); code(err) != phiguard.ErrInvalid {
		t.Errorf("second write off: %v", err)
	}

	// Keep-for-N-days (30 by default) counts from the end.
	if run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, end.AddDate(0, 0, 29), up); err != nil || run.Residents != 0 {
		t.Fatalf("erased early: %+v %v", run, err)
	}
	if run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, end.AddDate(0, 0, 30), failingEraser{}); err == nil || run.Residents != 1 {
		// r2 has no files and goes; r1 waits for its photo.
		t.Fatalf("with files refused: %+v %v", run, err)
	}
	if got, _ := f.store.GetResident(ctx, synthTenant, w.r1.ID); got.ErasedAt != nil {
		t.Fatal("erased with its photo still there")
	}
	run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, end.AddDate(0, 0, 30), up)
	if err != nil || run.Residents != 1 || run.Files != 1 {
		t.Fatalf("erase %+v %v", run, err)
	}

	for _, id := range []string{w.r1.ID, w.r2.ID} {
		got, err := f.svc.GetResident(ctx, admin, id)
		if err != nil || got.ErasedAt == nil || got.FirstName != property.ErasedFirstName || got.LastName != property.ErasedLastName ||
			got.Email != "" || got.Phone != "" || got.EmailOK || got.SMSOK || !got.Archived {
			t.Errorf("resident %+v %v", got, err)
		}
	}
	for _, d := range []property.Document{resDoc, leaseDoc} {
		if _, _, err := f.svc.GetDocument(ctx, admin, d.ID); code(err) != phiguard.ErrNotFound {
			t.Errorf("erased document %s read: %v", d.Title, err)
		}
	}
	if list, _ := f.svc.ListDocuments(ctx, admin, property.OwnerLease, w.lease.ID); len(list) != 1 || list[0].Title != property.ErasedTitle {
		t.Errorf("lease documents %+v", list)
	}
	if _, _, err := f.svc.GetDocument(ctx, admin, unitDoc.ID); err != nil {
		t.Errorf("the unit's own document went: %v", err)
	}
	if _, _, err := up.Open(ctx, admin, file.ID); err == nil {
		t.Error("the photo still opens")
	}
	if got, _ := f.svc.RequestMedia(ctx, admin, r.ID); len(got) != 0 {
		t.Errorf("erased media listed: %d", len(got))
	}
	if q, _ := f.store.GetRequest(ctx, synthTenant, r.ID); q.Details != "" || q.Summary != "SYNTH drip" {
		t.Errorf("request %+v", q)
	}
	if l, err := f.svc.LeaseLedger(ctx, admin, w.lease.ID); err != nil || len(l.Charges) == 0 {
		t.Errorf("ledger after erase %+v %v", l, err)
	}
	if _, err := f.svc.UpdateResident(ctx, admin, w.r1.ID, ResidentInput{FirstName: "SYNTH Ada", LastName: "Back"}); err == nil {
		t.Error("an erased resident was renamed")
	}
	if run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, late, up); err != nil || run.Residents != 0 {
		t.Errorf("second run %+v %v", run, err)
	}
	if !has(chain(t, f.log), ActionResidentErase, OutcomeAllowed) || !has(chain(t, f.log), uploads.ActionErase, OutcomeAllowed) {
		t.Error("no erase audit")
	}

	// A job with no name, or the module off, erases nothing.
	if _, err := f.svc.EraseDue(ctx, authz.SystemJob{}, synthTenant, late, up); err == nil {
		t.Error("nameless job ran")
	}
	f.cfg.c.Enabled = false
	if run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, late, up); err != nil || run.Residents != 0 {
		t.Errorf("module off %+v %v", run, err)
	}
}

// A resident still on an active lease, or with no lease, is never due.
func TestDueForErase(t *testing.T) {
	ended := func(id string, on time.Time) property.Lease {
		return property.Lease{ID: id, Status: property.Ended, EndedOn: &on}
	}
	today := date(2026, 12, 31)
	for _, c := range []struct {
		name   string
		leases []property.Lease
		owes   map[string]bool
		want   bool
	}{
		{"no lease", nil, nil, false},
		{"active", []property.Lease{{ID: "a", Status: property.Active}}, nil, false},
		{"ended long ago", []property.Lease{ended("a", date(2026, 1, 1))}, nil, true},
		{"one still owes", []property.Lease{ended("a", date(2026, 1, 1)), ended("b", date(2026, 2, 1))}, map[string]bool{"b": true}, false},
		{"last ended recently", []property.Lease{ended("a", date(2026, 1, 1)), ended("b", date(2026, 12, 15))}, nil, false},
	} {
		if got := dueForErase(c.leases, c.owes, today, 30); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
