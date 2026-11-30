package proppg

import (
	"context"
	"strings"
	"testing"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// Erasing a resident against PostgreSQL: one transaction overwrites the
// resident with the tombstone, drops a document's sealed bytes, marks the
// media erased and blanks the request's details; the checks refuse a half
// tombstone, and an erased resident cannot be renamed.
func TestEraseResidentLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB
	propID, unitID, resID, leaseID := newID(t), newID(t), newID(t), newID(t)
	want(t, "property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	res := synthResident(a, resID, "SYNTH Ada")
	want(t, "resident", s.InsertResident(ctx, res, e.userA), nil)
	want(t, "lease", s.InsertLease(ctx, synthLease(a, unitID, leaseID, resID), e.userA), nil)
	content := []byte("SYNTH signed lease")
	doc := synthDocument(a, leaseID, newID(t), content)
	want(t, "document", s.InsertDocument(ctx, doc, content, e.userA), nil)
	req := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, ResidentID: resID, Category: property.Plumbing, Priority: property.Normal,
		Summary: "SYNTH drip", Details: "SYNTH Ada says call her cell", Status: property.Open, AssigneeUserID: e.userA, Synthetic: true,
		CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "request", s.InsertRequest(ctx, req, e.userA), nil)
	m := property.Media{ID: newID(t), TenantID: a, RequestID: req.ID, Kind: property.Photo, Phase: property.Before, CreatedBy: e.userA,
		Synthetic: true, CreatedAt: synthNow}
	want(t, "media", s.InsertMedia(ctx, m), nil)
	at := synthNow
	m.UploadID, m.SHA256, m.Size, m.ContentType, m.ReceivedAt = newID(t), strings.Repeat("cd", 32), 10, "image/jpeg", &at
	want(t, "attach", s.AttachMedia(ctx, m), nil)

	er := propsvc.Erasure{Resident: res.Erase(synthNow), DocumentIDs: []string{doc.ID}, MediaIDs: []string{m.ID}, RequestIDs: []string{req.ID}, At: synthNow}
	other := er
	other.Resident.TenantID = b
	want(t, "erase from another tenant", s.EraseResident(ctx, b, other), propsvc.ErrNotFound)
	half := er
	half.Resident.Email = "synth-res@example.com"
	if err := s.EraseResident(ctx, a, half); err == nil {
		t.Fatal("a half tombstone saved")
	}
	want(t, "erase", s.EraseResident(ctx, a, er), nil)
	want(t, "erase again", s.EraseResident(ctx, a, er), propsvc.ErrConflict)

	got, err := s.GetResident(ctx, a, resID)
	// The store keeps no names: the tombstone is the customers module's.
	if err != nil || got.ErasedAt == nil || got.FirstName != "" || got.Email != "" || got.Phone != "" || got.EmailOK || !got.Archived {
		t.Fatalf("resident %+v %v", got, err)
	}
	d, bytes, err := s.GetDocument(ctx, a, doc.ID)
	if err != nil || d.ErasedAt == nil || d.Title != property.ErasedTitle || d.SHA256 != "" || bytes != nil {
		t.Fatalf("document %+v %d %v", d, len(bytes), err)
	}
	if sealed, err := ownerBool(ctx, e, a, `SELECT content_enc IS NOT NULL FROM property_documents WHERE id = $1::uuid`, doc.ID); err != nil || sealed {
		t.Fatalf("sealed bytes kept: %v %v", sealed, err)
	}
	if list, _ := s.ListMedia(ctx, a, req.ID); len(list) != 1 || list[0].ErasedAt == nil {
		t.Fatalf("media %+v", list)
	}
	if q, _ := s.GetRequest(ctx, a, req.ID); q.Details != "" || q.Summary != "SYNTH drip" {
		t.Fatalf("request %+v", q)
	}
	renamed := got
	renamed.ErasedAt, renamed.FirstName, renamed.LastName, renamed.Archived = nil, "SYNTH Ada", "Back", false
	want(t, "rename erased", s.UpdateResident(ctx, renamed), propsvc.ErrConflict)
	want(t, "rename unknown", s.UpdateResident(ctx, synthResident(a, newID(t), "SYNTH Nobody")), propsvc.ErrNotFound)
	// The database's own check holds the tombstone even if code did not.
	if _, err := ownerBool(ctx, e, a, `UPDATE property_residents SET email = 'synth-back@example.com' WHERE id = $1::uuid RETURNING true`, resID); err == nil {
		t.Error("the tombstone check let an email back")
	}
}

// ownerBool runs one statement as the owner inside the tenant, and rolls
// back.
func ownerBool(ctx context.Context, e env, tenantID, sql string, args ...any) (bool, error) {
	tx, err := e.owner.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return false, err
	}
	var v bool
	err = tx.QueryRow(ctx, sql, args...).Scan(&v)
	return v, err
}
