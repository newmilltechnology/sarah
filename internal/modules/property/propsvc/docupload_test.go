package propsvc

import (
	"bytes"
	"context"
	"io"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// synthPDF is a few bytes that start like a PDF: synthetic, not a lease.
var synthPDF = append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("SYNTH page "), 30)...)

// A signed lease scanned to a PDF: the administrator starts it, the core's
// upload path carries the bytes, and the document is listed once the file
// is the one declared. It is erased with the lease's last resident.
func TestDocumentUpload(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	up := uploadsFor(t, f)
	admin2 := actor(synthTech2, authz.RoleAdmin)
	f.store.AddStaff(synthTenant, synthTech)
	tech := actor(synthTech, authz.RoleMaintenanceTech)

	in := DocumentStart{OwnerType: property.OwnerLease, OwnerID: w.lease.ID, Title: "SYNTH signed lease", Kind: property.LeaseDoc,
		ContentType: "application/pdf", Size: int64(len(synthPDF)), SHA256: sum(synthPDF)}
	if _, err := f.svc.StartDocument(ctx, desk, in); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk started a scan: %v", err)
	}
	for name, mut := range map[string]func(*DocumentStart){
		"text":      func(d *DocumentStart) { d.ContentType = "text/plain" },
		"too large": func(d *DocumentStart) { d.Size = property.MaxUploadedDocumentBytes + 1 },
		"no hash":   func(d *DocumentStart) { d.SHA256 = "" },
	} {
		bad := in
		mut(&bad)
		if _, err := f.svc.StartDocument(ctx, admin, bad); code(err) != phiguard.ErrInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	missing := in
	missing.OwnerID = synthOther
	if _, err := f.svc.StartDocument(ctx, admin, missing); err == nil {
		t.Error("started on a lease that is not there")
	}

	d, err := f.svc.StartDocument(ctx, admin, in)
	if err != nil || !d.Pending() {
		t.Fatalf("start %+v %v", d, err)
	}
	if list, _ := f.svc.ListDocuments(ctx, admin, property.OwnerLease, w.lease.ID); len(list) != 0 {
		t.Error("a pending document is listed")
	}
	if _, _, err := f.svc.GetDocument(ctx, admin, d.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("pending document read: %v", err)
	}
	// Only its starter may send it, and only the declared file is kept.
	if _, err := send(ctx, up, admin2, KindDocument, d.ID, "application/pdf", synthPDF); err == nil {
		t.Error("another administrator sent the file")
	}
	other := append(bytes.Clone(synthPDF), '!')
	if _, err := send(ctx, up, admin, KindDocument, d.ID, "application/pdf", other); err == nil {
		t.Error("a different file was attached")
	}
	if _, err := send(ctx, up, admin, KindRequestPhoto, d.ID, "image/jpeg", synthJPEG); err == nil {
		t.Error("a photo kind was attached to a document")
	}
	file, err := send(ctx, up, admin, KindDocument, d.ID, "application/pdf", synthPDF)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := send(ctx, up, admin, KindDocument, d.ID, "application/pdf", synthPDF); err == nil {
		t.Error("a second file was attached")
	}

	list, err := f.svc.ListDocuments(ctx, admin, property.OwnerLease, w.lease.ID)
	if err != nil || len(list) != 1 || list[0].UploadID != file.ID || list[0].Pending() {
		t.Fatalf("list %+v %v", list, err)
	}
	got, content, err := f.svc.GetDocument(ctx, desk, d.ID)
	if err != nil || content != nil || got.UploadID != file.ID {
		t.Errorf("get %+v %v", got, err)
	}
	_, rd, err := up.Open(ctx, desk, file.ID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	b, _ := io.ReadAll(rd)
	rd.Close()
	if !bytes.Equal(b, synthPDF) {
		t.Error("the file read back differs")
	}
	if _, _, err := up.Open(ctx, tech, file.ID); err == nil {
		t.Error("a tech read a lease")
	}
	if !has(chain(t, f.log), ActionDocumentAttach, OutcomeAllowed) || !has(chain(t, f.log), ActionDocumentAttach, OutcomeDenied) {
		t.Error("attach not audited")
	}

	// Lease end: the file goes with the last resident's erasure.
	end := date(2026, 11, 1)
	if _, err := f.svc.EndLease(ctx, desk, w.lease.ID, end); err != nil {
		t.Fatal(err)
	}
	if ar, _ := f.svc.Arrears(ctx, admin); len(ar) == 1 {
		if _, err := f.svc.WriteOff(ctx, admin, w.lease.ID, end); err != nil {
			t.Fatal(err)
		}
	}
	run, err := f.svc.EraseDue(ctx, eraseJob, synthTenant, end.AddDate(0, 0, 30), up)
	if err != nil || run.Residents != 2 || run.Files != 1 {
		t.Fatalf("erase %+v %v", run, err)
	}
	if _, _, err := up.Open(ctx, admin, file.ID); err == nil {
		t.Error("the scanned lease outlived its residents")
	}
	if list, _ := f.svc.ListDocuments(ctx, admin, property.OwnerLease, w.lease.ID); len(list) != 1 || list[0].Title != property.ErasedTitle {
		t.Errorf("after erase %+v", list)
	}
}
