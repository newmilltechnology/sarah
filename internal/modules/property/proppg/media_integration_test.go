package proppg

import (
	"context"
	"strings"
	"testing"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// Request media against PostgreSQL: made unattached, attached once, kept per
// tenant.
func TestRequestMediaLive(t *testing.T) {
	ctx := context.Background()
	e := setup(ctx, t)
	s, a, b := e.store, e.tenantA, e.tenantB
	propID, unitID := newID(t), newID(t)
	want(t, "property", s.InsertProperty(ctx, synthProperty(a, propID), e.userA), nil)
	want(t, "unit", s.InsertUnit(ctx, synthUnit(a, propID, unitID, "2B"), e.userA), nil)
	req := property.Request{ID: newID(t), TenantID: a, UnitID: unitID, Category: property.Plumbing, Priority: property.Normal,
		Summary: "SYNTH drip", Status: property.Open, AssigneeUserID: e.userA, Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	want(t, "request", s.InsertRequest(ctx, req, e.userA), nil)

	m := property.Media{ID: newID(t), TenantID: a, RequestID: req.ID, Kind: property.Photo, Phase: property.Before,
		Location: &property.Location{Latitude: 21.3, Longitude: -157.8, AccuracyM: 12}, CreatedBy: e.userA, Synthetic: true, CreatedAt: synthNow}
	want(t, "media", s.InsertMedia(ctx, m), nil)
	other := m
	other.ID, other.TenantID = newID(t), b
	want(t, "media on another tenant's request", s.InsertMedia(ctx, other), propsvc.ErrNotFound)
	noLoc := m
	noLoc.ID, noLoc.Location, noLoc.Kind = newID(t), nil, property.Video
	want(t, "media without a location", s.InsertMedia(ctx, noLoc), nil)

	got, err := s.GetMedia(ctx, a, m.ID)
	if err != nil || got.Attached() || got.Location == nil || *got.Location != *m.Location {
		t.Fatalf("media read back %+v %v", got, err)
	}
	if _, err := s.GetMedia(ctx, b, m.ID); err != propsvc.ErrNotFound {
		t.Fatalf("other tenant reads media: %v", err)
	}
	at := synthNow
	m.UploadID, m.SHA256, m.Size, m.ContentType, m.ReceivedAt = newID(t), strings.Repeat("ab", 32), 1234, "image/jpeg", &at
	want(t, "attach", s.AttachMedia(ctx, m), nil)
	want(t, "attach again", s.AttachMedia(ctx, m), propsvc.ErrConflict)
	ghost := m
	ghost.ID = newID(t)
	want(t, "attach unknown", s.AttachMedia(ctx, ghost), propsvc.ErrNotFound)
	dup := noLoc
	dup.UploadID, dup.SHA256, dup.Size, dup.ContentType, dup.ReceivedAt = m.UploadID, m.SHA256, 1, "video/mp4", &at
	want(t, "same upload twice", s.AttachMedia(ctx, dup), propsvc.ErrDuplicate)

	list, err := s.ListMedia(ctx, a, req.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list %+v %v", list, err)
	}
	for _, x := range list { // same created_at: order is by id
		if x.ID == m.ID && (!x.Attached() || x.SHA256 != m.SHA256) || x.ID == noLoc.ID && (x.Attached() || x.Location != nil) {
			t.Errorf("listed %+v", x)
		}
	}
	if list[0].ID > list[1].ID {
		t.Error("ties not ordered by id")
	}
	if l, _ := s.ListMedia(ctx, b, req.ID); len(l) != 0 {
		t.Fatal("other tenant lists media")
	}
}
