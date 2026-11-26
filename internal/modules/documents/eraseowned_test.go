package documents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// flakyStore is the core's in-memory upload store with an Erase that fails
// while failErase is set.
type flakyStore struct {
	*uploads.MemoryStore
	failErase bool
}

func (s *flakyStore) Erase(ctx context.Context, tenantID, id string, at time.Time) error {
	if s.failErase {
		return errors.New("synthetic erase failure")
	}
	return s.MemoryStore.Erase(ctx, tenantID, id, at)
}

var synthJob = authz.SystemJob{Name: "synth"}

// owned files a ready and a pending document on rec-1, and a ready one on
// rec-2, returning the first two and the ready one's upload id.
func owned(t *testing.T, f *fixture) (ready, pending Document, uploadID string) {
	t.Helper()
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	var err error
	if ready, err = f.svc.Start(ctx, a, start("rec-1")); err != nil {
		t.Fatal(err)
	}
	file, err := f.upload(t, a, ready)
	if err != nil {
		t.Fatal(err)
	}
	if pending, err = f.svc.Start(ctx, a, start("rec-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Put(ctx, a, Put{OwnerType: "synth.record", OwnerID: "rec-2", Title: "SYNTH other", ContentType: "application/pdf", Body: synthPDF}); err != nil {
		t.Fatal(err)
	}
	return ready, pending, file.ID
}

func TestEraseOwnedRefusals(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	owned(t, f)
	for name, job := range map[string]authz.SystemJob{"other module": {Name: "tasks"}, "documents itself": {Name: JobName}, "no name": {}} {
		if _, err := f.svc.EraseOwned(ctx, job, tID, "synth.record", "rec-1"); codeOf(err) != phiguard.ErrForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !f.has(t, ActionEraseOwned, OutcomeDenied) {
		t.Error("wrong job not audited")
	}
	if _, err := f.svc.EraseOwned(ctx, synthJob, tID, "nobody.here", "rec-1"); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("unknown type: %v", err)
	}
	if _, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "bad id"); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("bad id: %v", err)
	}
	if _, err := f.svc.EraseOwned(ctx, synthJob, "not-a-tenant", "synth.record", "rec-1"); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("bad tenant: %v", err)
	}
	list, _ := f.svc.List(ctx, actor(admin, authz.RoleAdmin), "synth.record", "rec-1")
	if len(list) != 1 {
		t.Error("a refused call erased something")
	}
	// A real owner type with no documents; Exists is not asked.
	f.missing["rec-9"] = true
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-9"); n != 0 || err != nil {
		t.Errorf("no documents: %d %v", n, err)
	}
}

func TestEraseOwnedErasesAllAndIsIdempotent(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	ready, pending, uploadID := owned(t, f)
	f.missing["rec-1"] = true // the owner is part way through its own erasure
	n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1")
	if n != 2 || err != nil {
		t.Fatalf("erase owned: %d %v", n, err)
	}
	for _, id := range []string{ready.ID, pending.ID} {
		d, _ := f.store.Get(ctx, tID, id)
		if d.Status() != Erased || d.Title != ErasedTitle || d.ErasedByJob != "synth" || d.ErasedBy != "" || d.Validate() != nil {
			t.Errorf("not erased: %+v", d)
		}
	}
	if d, _ := f.store.Get(ctx, tID, ready.ID); d.FileErasedAt == nil {
		t.Error("file not marked erased")
	}
	if _, _, err := f.files.Open(ctx, actor(admin, authz.RoleAdmin), uploadID); err == nil {
		t.Error("the file still opens")
	}
	erases := 0
	for _, e := range f.events(t) {
		if e.Action == ActionErase && e.Outcome == OutcomeAllowed && e.Source == "system:synth" && e.ActorUserID == "" {
			erases++
		}
		if e.Action == ActionEraseOwned && e.Outcome == OutcomeAllowed && e.ObjectID != "rec-1#2" && e.ObjectID != "rec-1#0" {
			t.Errorf("erase_owned row: %+v", e)
		}
	}
	if erases != 2 || !f.has(t, ActionEraseOwned, OutcomeAllowed) || !f.has(t, uploads.ActionErase, OutcomeAllowed) {
		t.Errorf("audit: %d erase rows", erases)
	}
	// The other owner's document is untouched.
	f.missing["rec-1"] = false
	if list, _ := f.svc.List(ctx, actor(admin, authz.RoleAdmin), "synth.record", "rec-2"); len(list) != 1 {
		t.Error("another owner's document was erased")
	}
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 0 || err != nil {
		t.Errorf("second call: %d %v", n, err)
	}
}

func TestEraseOwnedRetriesFailedFiles(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	ready, _, uploadID := owned(t, f)
	f.upStore.failErase = true
	n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1")
	if err == nil || n != 2 {
		t.Fatalf("failing files: %d %v", n, err)
	}
	if !f.has(t, ActionEraseOwned, OutcomeError) {
		t.Error("failure not audited")
	}
	if d, _ := f.store.Get(ctx, tID, ready.ID); d.Status() != Erased || d.FileErasedAt != nil {
		t.Fatalf("after failure: %+v", d)
	}
	f.upStore.failErase = false
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 0 || err != nil {
		t.Fatalf("retry: %d %v", n, err)
	}
	if d, _ := f.store.Get(ctx, tID, ready.ID); d.FileErasedAt == nil {
		t.Error("retry did not mark the file")
	}
	if _, _, err := f.files.Open(ctx, actor(admin, authz.RoleAdmin), uploadID); err == nil {
		t.Error("the file still opens after the retry")
	}
}

// An upload in flight cannot attach to, or finish on, a document erased
// meanwhile.
func TestNoAttachAfterEraseOwned(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	d, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	up, err := f.files.Start(ctx, a, uploads.StartRequest{Module: Name, Kind: UploadKind, Ref: d.ID,
		ContentType: d.ContentType, SHA256: d.SHA256, Size: d.Size})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.PutChunk(ctx, a, up, 0, synthPDF); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 1 || err != nil {
		t.Fatalf("erase owned: %d %v", n, err)
	}
	if err := f.svc.mayUpload(ctx, a, d.ID); err == nil {
		t.Error("mayUpload allows an erased document")
	}
	file := uploads.File{ID: up, TenantID: tID, Module: Name, Kind: UploadKind, Ref: d.ID, ContentType: d.ContentType,
		SHA256: d.SHA256, Size: d.Size, CreatedBy: desk}
	if err := f.svc.attached(ctx, a, d.ID, file); err == nil {
		t.Error("attached to an erased document")
	}
	if _, err := f.files.Finish(ctx, a, up); err == nil {
		t.Error("the upload finished")
	}
	if got, _ := f.store.Get(ctx, tID, d.ID); got.UploadID != "" {
		t.Error("an upload id was recorded")
	}
}

func TestEraseOwnedWithoutFiles(t *testing.T) {
	ctx := context.Background()
	// No file at all: pending documents erase without the upload path.
	f := newFixture(t, false)
	for i := 0; i < 2; i++ {
		d := Document{ID: []string{"7e7e7e7e-0000-4000-8000-0000000000d1", "7e7e7e7e-0000-4000-8000-0000000000d2"}[i], TenantID: tID,
			OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH", ContentType: "application/pdf", Size: 1, SHA256: sum(synthPDF),
			CreatedBy: desk, CreatedAt: synthNow, Synthetic: true}
		if err := f.store.Insert(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 2 || err != nil {
		t.Fatalf("no files needed: %d %v", n, err)
	}
	// A document with a file, and no upload path: refused before anything.
	withFile := Document{ID: "7e7e7e7e-0000-4000-8000-0000000000d3", TenantID: tID, OwnerType: "synth.record", OwnerID: "rec-2",
		Title: "SYNTH", ContentType: "application/pdf", Size: 1, SHA256: sum(synthPDF), UploadID: "7e7e7e7e-0000-4000-8000-0000000000e3",
		CreatedBy: desk, CreatedAt: synthNow, Synthetic: true}
	if err := f.store.Insert(ctx, withFile); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-2"); codeOf(err) != phiguard.ErrInternal {
		t.Errorf("file without upload path: %v", err)
	}
	if d, _ := f.store.Get(ctx, tID, withFile.ID); d.Status() == Erased {
		t.Error("erased although its file could not be")
	}
}

// onDisk reports whether any chunk of upload id is left in the upload
// folder.
func (f *fixture) onDisk(t *testing.T, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(f.dir, tID, id))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// bigPDF is a synthetic PDF of two chunks.
func bigPDF() []byte {
	b := make([]byte, uploads.ChunkBytes+uploads.ChunkBytes/2)
	copy(b, "%PDF-1.4\nSYNTH")
	for i := 14; i < len(b); i++ {
		b[i] = 'x'
	}
	return b
}

// Core's end-to-end case: uploads in flight, partly or fully sent but not
// finished, and one finished and attached. EraseOwned erases all three
// through the core by ref: the unfinished ones fail at Finish, and no
// bytes of any is left on disk.
func TestEraseOwnedErasesInFlightUploads(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	big := bigPDF()

	partDoc, err := f.svc.Start(ctx, a, Start{OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH big", ContentType: "application/pdf",
		Size: int64(len(big)), SHA256: sum(big)})
	if err != nil {
		t.Fatal(err)
	}
	part, err := f.files.Start(ctx, a, uploads.StartRequest{Module: Name, Kind: UploadKind, Ref: partDoc.ID,
		ContentType: partDoc.ContentType, SHA256: partDoc.SHA256, Size: partDoc.Size})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.PutChunk(ctx, a, part, 0, big[:uploads.ChunkBytes]); err != nil {
		t.Fatal(err)
	}

	fullDoc, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.files.Start(ctx, a, uploads.StartRequest{Module: Name, Kind: UploadKind, Ref: fullDoc.ID,
		ContentType: fullDoc.ContentType, SHA256: fullDoc.SHA256, Size: fullDoc.Size})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.PutChunk(ctx, a, full, 0, synthPDF); err != nil {
		t.Fatal(err)
	}

	doneDoc, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	done, err := f.upload(t, a, doneDoc)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{part, full, done.ID} {
		if !f.onDisk(t, id) {
			t.Fatalf("upload %s has no bytes before the erasure", id)
		}
	}

	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 3 || err != nil {
		t.Fatalf("erase owned: %d %v", n, err)
	}
	if err := f.files.PutChunk(ctx, a, part, 1, big[uploads.ChunkBytes:]); err == nil {
		t.Error("a chunk was taken after the erasure")
	}
	for _, id := range []string{part, full} {
		if _, err := f.files.Finish(ctx, a, id); err == nil {
			t.Errorf("upload %s finished after the erasure", id)
		}
	}
	for _, id := range []string{part, full, done.ID} {
		if f.onDisk(t, id) {
			t.Errorf("bytes of upload %s left on disk", id)
		}
	}
	if _, _, err := f.files.Open(ctx, actor(admin, authz.RoleAdmin), done.ID); err == nil {
		t.Error("the finished file still opens")
	}
	for _, d := range []Document{partDoc, fullDoc, doneDoc} {
		got, _ := f.store.Get(ctx, tID, d.ID)
		if got.Status() != Erased || got.FileErasedAt == nil {
			t.Errorf("document not erased and marked: %+v", got)
		}
	}
	if n, err := f.svc.EraseOwned(ctx, synthJob, tID, "synth.record", "rec-1"); n != 0 || err != nil {
		t.Errorf("second call: %d %v", n, err)
	}
}

// The admin Erase reaches an upload in flight the same way.
func TestAdminEraseErasesInFlightUpload(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	d, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	up, err := f.files.Start(ctx, a, uploads.StartRequest{Module: Name, Kind: UploadKind, Ref: d.ID,
		ContentType: d.ContentType, SHA256: d.SHA256, Size: d.Size})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.PutChunk(ctx, a, up, 0, synthPDF); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Erase(ctx, actor(admin, authz.RoleAdmin), d.ID); err != nil {
		t.Fatalf("erase: %v", err)
	}
	if _, err := f.files.Finish(ctx, a, up); err == nil {
		t.Error("finished after the erasure")
	}
	if f.onDisk(t, up) {
		t.Error("bytes left on disk")
	}
	if got, _ := f.store.Get(ctx, tID, d.ID); got.FileErasedAt == nil {
		t.Error("not marked")
	}
}
