package proppg

import (
	"context"
	"strings"
	"testing"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// A document sent over the upload path, against PostgreSQL: saved pending
// with no bytes, takes its upload's id once, and reads back without bytes.
func TestDocumentUploadLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB
	propID, unitID, resID, leaseID := newID(t), newID(t), newID(t), newID(t)
	want(t, "property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	want(t, "resident", s.InsertResident(ctx, synthResident(a, resID, "SYNTH Ada"), e.userA), nil)
	want(t, "lease", s.InsertLease(ctx, synthLease(a, unitID, leaseID, resID), e.userA), nil)

	d := property.Document{ID: newID(t), TenantID: a, OwnerType: property.OwnerLease, OwnerID: leaseID, Title: "SYNTH signed lease",
		Kind: property.LeaseDoc, ContentType: "application/pdf", Size: property.MaxDocumentBytes + 1, SHA256: strings.Repeat("ab", 32),
		ByUpload: true, CreatedBy: e.userA, Synthetic: true, CreatedAt: synthNow}
	want(t, "with bytes", s.InsertDocument(ctx, d, []byte("SYNTH"), e.userA), ErrInvalid)
	want(t, "pending", s.InsertDocument(ctx, d, nil, e.userA), nil)
	got, content, err := s.GetDocument(ctx, a, d.ID)
	if err != nil || content != nil || !got.Pending() || got.CreatedBy != e.userA || got.Size != d.Size {
		t.Fatalf("pending read %+v %v", got, err)
	}
	upload := newID(t)
	want(t, "another tenant attaches", s.AttachDocument(ctx, b, d.ID, upload), propsvc.ErrNotFound)
	want(t, "attach", s.AttachDocument(ctx, a, d.ID, upload), nil)
	want(t, "attach again", s.AttachDocument(ctx, a, d.ID, newID(t)), propsvc.ErrConflict)
	got, content, err = s.GetDocument(ctx, a, d.ID)
	if err != nil || content != nil || got.UploadID != upload || got.Pending() {
		t.Fatalf("attached read %+v %v", got, err)
	}
	list, err := s.ListDocuments(ctx, a, property.OwnerLease, leaseID)
	if err != nil || len(list) != 1 || list[0].UploadID != upload {
		t.Fatalf("list %+v %v", list, err)
	}
	// Erasing it drops the title and hash; its file goes through the core.
	r, _ := s.GetResident(ctx, a, resID)
	want(t, "erase", s.EraseResident(ctx, a, propsvc.Erasure{Resident: r.Erase(synthNow), DocumentIDs: []string{d.ID}, At: synthNow}), nil)
	got, _, err = s.GetDocument(ctx, a, d.ID)
	if err != nil || got.ErasedAt == nil || got.Title != property.ErasedTitle || got.SHA256 != "" {
		t.Errorf("erased %+v %v", got, err)
	}
}
