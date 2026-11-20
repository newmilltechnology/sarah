package propsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// synthJPEG is a few bytes that start like a JPEG: synthetic, not a photo.
var synthJPEG = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte("SYNTH"), 40)...)

// uploadsFor runs the core's upload service in memory with this module's
// kinds registered.
func uploadsFor(t *testing.T, f *fixture) *uploads.Service {
	t.Helper()
	blobs, err := uploads.NewBlobs(t.TempDir(), bytes.Repeat([]byte{0x5a}, 32)) // a synthetic test key
	if err != nil {
		t.Fatal(err)
	}
	up, err := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(f.log), func() time.Time { return f.now })
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range f.svc.UploadKinds() {
		if err := up.Register(k); err != nil {
			t.Fatalf("register %s: %v", k.Name, err)
		}
	}
	return up
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// send runs one whole upload of data as a for the media row ref.
func send(ctx context.Context, up *uploads.Service, a authz.Actor, kind, ref, ct string, data []byte) (uploads.File, error) {
	id, err := up.Start(ctx, a, uploads.StartRequest{Module: UploadModule, Kind: kind, Ref: ref, ContentType: ct, SHA256: sum(data), Size: int64(len(data))})
	if err != nil {
		return uploads.File{}, err
	}
	if err := up.PutChunk(ctx, a, id, 0, data); err != nil {
		return uploads.File{}, err
	}
	return up.Finish(ctx, a, id)
}

// A tech's before photo goes through the core's upload path onto the job,
// with the phone's location and the server's receive time; the office sees
// it, other workers do not.
func TestRequestMedia(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	w := build(t, f)
	up := uploadsFor(t, f)
	tech := actor(synthTech, authz.RoleMaintenanceTech)
	tech2 := actor(synthTech2, authz.RoleMaintenanceTech)
	f.store.AddStaff(synthTenant, synthTech)
	f.store.AddStaff(synthTenant, synthTech2)

	r, err := f.svc.OpenRequest(ctx, desk, RequestInput{UnitID: w.unit.ID, Category: property.Plumbing, Priority: property.Normal, Summary: "SYNTH drip"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ApproveRequest(ctx, admin, r.ID, Assignee{UserID: synthTech}); err != nil {
		t.Fatal(err)
	}
	loc := &property.Location{Latitude: 21.3, Longitude: -157.8, AccuracyM: 12}

	// Only the assigned tech (or the admin) may start media; values are checked.
	if _, err := f.svc.StartMedia(ctx, tech2, r.ID, MediaInput{Kind: property.Photo, Phase: property.Before}); code(err) != phiguard.ErrNotFound {
		t.Errorf("another tech started media: %v", err)
	}
	if _, err := f.svc.StartMedia(ctx, desk, r.ID, MediaInput{Kind: property.Photo, Phase: property.Before}); code(err) != phiguard.ErrForbidden {
		t.Errorf("front desk started media: %v", err)
	}
	if _, err := f.svc.StartMedia(ctx, tech, r.ID, MediaInput{Kind: "audio", Phase: property.Before}); code(err) != phiguard.ErrInvalid {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := f.svc.StartMedia(ctx, tech, r.ID, MediaInput{Kind: property.Photo, Phase: property.Before, Location: &property.Location{Latitude: 91}}); code(err) != phiguard.ErrInvalid {
		t.Errorf("bad latitude: %v", err)
	}
	m, err := f.svc.StartMedia(ctx, tech, r.ID, MediaInput{Kind: property.Photo, Phase: property.Before, Location: loc})
	if err != nil {
		t.Fatal(err)
	}

	// The upload path asks this module: wrong kind, wrong user, refused.
	if _, err := send(ctx, up, tech, KindRequestVideo, m.ID, "video/mp4", synthJPEG); err == nil {
		t.Error("a photo row took a video upload")
	}
	if _, err := send(ctx, up, tech2, KindRequestPhoto, m.ID, "image/jpeg", synthJPEG); err == nil {
		t.Error("another tech uploaded onto the row")
	}
	f.now = f.now.Add(time.Minute)
	file, err := send(ctx, up, tech, KindRequestPhoto, m.ID, "image/jpeg", synthJPEG)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := send(ctx, up, tech, KindRequestPhoto, m.ID, "image/jpeg", synthJPEG); err == nil {
		t.Error("a second file attached to the same row")
	}

	got, err := f.svc.RequestMedia(ctx, admin, r.ID)
	if err != nil || len(got) != 1 {
		t.Fatalf("office media %d %v", len(got), err)
	}
	g := got[0]
	if g.UploadID != file.ID || g.SHA256 != sum(synthJPEG) || g.Size != int64(len(synthJPEG)) || g.ReceivedAt == nil || !g.ReceivedAt.Equal(f.now) ||
		g.Location == nil || *g.Location != *loc || g.Phase != property.Before || g.CreatedBy != synthTech {
		t.Errorf("media %+v", g)
	}
	if mine, err := f.svc.RequestMedia(ctx, tech, r.ID); err != nil || len(mine) != 1 {
		t.Errorf("tech media %d %v", len(mine), err)
	}
	if _, err := f.svc.RequestMedia(ctx, tech2, r.ID); code(err) != phiguard.ErrNotFound {
		t.Errorf("another tech listed media: %v", err)
	}

	// Reading the bytes back: the office and the tech, not another tech.
	for _, a := range []authz.Actor{admin, desk, tech} {
		_, rc, err := up.Open(ctx, a, file.ID)
		if err != nil {
			t.Fatalf("%s open: %v", a.Role, err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(b, synthJPEG) {
			t.Errorf("%s read other bytes", a.Role)
		}
	}
	if _, _, err := up.Open(ctx, tech2, file.ID); err == nil {
		t.Error("another tech read the photo")
	}

	// A job closed between start and finish refuses the file.
	m2, err := f.svc.StartMedia(ctx, tech, r.ID, MediaInput{Kind: property.Photo, Phase: property.After})
	if err != nil {
		t.Fatal(err)
	}
	id, err := up.Start(ctx, tech, uploads.StartRequest{Module: UploadModule, Kind: KindRequestPhoto, Ref: m2.ID, ContentType: "image/jpeg",
		SHA256: sum(synthJPEG), Size: int64(len(synthJPEG))})
	if err != nil {
		t.Fatal(err)
	}
	if err := up.PutChunk(ctx, tech, id, 0, synthJPEG); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MoveMyJob(ctx, tech, r.ID, property.Done); err != nil {
		t.Fatal(err)
	}
	if _, err := up.Finish(ctx, tech, id); err == nil {
		t.Error("a file finished on a closed job")
	}
	if got, _ := f.svc.RequestMedia(ctx, admin, r.ID); len(got) != 1 {
		t.Errorf("media after a refused finish: %d", len(got))
	}
	// The office still sees the finished job's photo; the tech no longer does.
	if _, _, err := up.Open(ctx, tech, file.ID); err == nil {
		t.Error("tech read a finished job's photo")
	}
	if _, _, err := up.Open(ctx, admin, file.ID); err != nil {
		t.Errorf("admin read after done: %v", err)
	}
	events := chain(t, f.log)
	for _, want := range [][2]string{{ActionMediaStart, OutcomeAllowed}, {ActionMediaAttach, OutcomeAllowed}, {ActionMediaAttach, OutcomeDenied}, {ActionMediaRead, OutcomeAllowed}} {
		if !has(events, want[0], want[1]) {
			t.Errorf("no audit %s %s", want[0], want[1])
		}
	}
}
