package documents

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/uploads"
)

var synthNow = time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

const (
	tID   = "7e7e7e7e-0000-4000-8000-000000000001"
	tID2  = "7e7e7e7e-0000-4000-8000-000000000002"
	admin = "7e7e7e7e-0000-4000-8000-0000000000a1"
	desk  = "7e7e7e7e-0000-4000-8000-0000000000a2"
	clin  = "7e7e7e7e-0000-4000-8000-0000000000a3"
	tech  = "7e7e7e7e-0000-4000-8000-0000000000a4"
)

var synthPDF = []byte("%PDF-1.4\nSYNTH synthetic document\n%%EOF\n")

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: tID, UserID: id, Role: role, MFAVerified: true}
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type fixture struct {
	svc      *Service
	store    *MemoryStore
	log      *audit.MemoryStore
	files    *uploads.Service
	upStore  *flakyStore
	dir      string // the upload folder
	set      *settings.Settings
	missing  map[string]bool // owner ids that do not exist
	noRead   map[string]bool // owner ids the owner refuses to read
	noWrite  map[string]bool // owner ids the owner refuses to write
	readOnly bool
}

func newFixture(t *testing.T, withFiles bool) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), log: audit.NewMemoryStore(), missing: map[string]bool{}, noRead: map[string]bool{},
		noWrite: map[string]bool{}}
	reg := NewRegistry()
	refuse := func(m map[string]bool) func(context.Context, authz.Actor, string) error {
		return func(_ context.Context, _ authz.Actor, id string) error {
			if m[id] {
				return errors.New("no")
			}
			return nil
		}
	}
	if err := reg.AddOwner(Owner{Type: "synth.record", Module: "synth", Class: phiguard.P1,
		Exists: func(_ context.Context, _, id string) error {
			if f.missing[id] {
				return errors.New("no")
			}
			return nil
		}, MayRead: refuse(f.noRead), MayWrite: refuse(f.noWrite)}); err != nil {
		t.Fatal(err)
	}
	r := settings.NewRegistry()
	if err := r.Register(Settings()...); err != nil {
		t.Fatal(err)
	}
	f.set = &settings.Settings{Registry: r, Store: settings.NewMemoryStore()}
	writer := audit.NewWriter(f.log)
	if withFiles {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			t.Fatal(err)
		}
		f.dir = t.TempDir()
		blobs, err := uploads.NewBlobs(f.dir, key)
		if err != nil {
			t.Fatal(err)
		}
		f.upStore = &flakyStore{MemoryStore: uploads.NewMemoryStore()}
		f.files, err = uploads.New(f.upStore, blobs, writer, func() time.Time { return synthNow })
		if err != nil {
			t.Fatal(err)
		}
	}
	var err error
	f.svc, err = New(Deps{Store: f.store, Writer: writer, Owners: reg, Settings: f.set, Files: f.files,
		Clock: func() time.Time { return synthNow }})
	if err != nil {
		t.Fatal(err)
	}
	if withFiles {
		if err := f.files.Register(f.svc.UploadKindDef()); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fixture) events(t *testing.T) []audit.Event {
	t.Helper()
	all, err := f.log.All(context.Background(), tID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, bad := audit.Verify(all); !ok {
		t.Fatalf("audit chain breaks at %d", bad)
	}
	return all
}

func (f *fixture) has(t *testing.T, action, outcome string) bool {
	t.Helper()
	for _, e := range f.events(t) {
		if e.Action == action && e.Outcome == outcome {
			return true
		}
	}
	return false
}

func codeOf(err error) phiguard.Code {
	if err == nil {
		return ""
	}
	return phiguard.ClientOf(err).Code
}

func start(owner string) Start {
	return Start{OwnerType: "synth.record", OwnerID: owner, Title: "SYNTH scan", ContentType: "application/pdf",
		Size: int64(len(synthPDF)), SHA256: sum(synthPDF)}
}

// upload sends synthPDF over the core's upload path for document d.
func (f *fixture) upload(t *testing.T, a authz.Actor, d Document) (uploads.File, error) {
	t.Helper()
	ctx := context.Background()
	id, err := f.files.Start(ctx, a, uploads.StartRequest{Module: Name, Kind: UploadKind, Ref: d.ID,
		ContentType: d.ContentType, SHA256: d.SHA256, Size: d.Size})
	if err != nil {
		return uploads.File{}, err
	}
	if err := f.files.PutChunk(ctx, a, id, 0, synthPDF); err != nil {
		return uploads.File{}, err
	}
	return f.files.Finish(ctx, a, id)
}

func TestRegistry(t *testing.T) {
	ok := func(context.Context, authz.Actor, string) error { return nil }
	exists := func(context.Context, string, string) error { return nil }
	good := Owner{Type: "tasks.item", Module: "tasks", Class: phiguard.P1, Exists: exists, MayRead: ok, MayWrite: ok}
	r := NewRegistry()
	if err := r.AddOwner(good); err != nil {
		t.Fatal(err)
	}
	if err := r.AddOwner(good); !errors.Is(err, ErrDuplicateOwner) {
		t.Errorf("duplicate type: %v", err)
	}
	bad := map[string]Owner{
		"type":     {Type: "Tasks", Module: "tasks", Class: phiguard.P1, Exists: exists, MayRead: ok, MayWrite: ok},
		"p3":       {Type: "notes.p3", Module: "notes", Class: phiguard.P3, Exists: exists, MayRead: ok, MayWrite: ok},
		"exists":   {Type: "a.b", Module: "a1", Class: phiguard.P1, MayRead: ok, MayWrite: ok},
		"mayread":  {Type: "a.c", Module: "a1", Class: phiguard.P1, Exists: exists, MayWrite: ok},
		"module":   {Type: "a.e", Class: phiguard.P1, Exists: exists, MayRead: ok, MayWrite: ok},
		"maywrite": {Type: "a.d", Module: "a1", Class: phiguard.P1, Exists: exists, MayRead: ok},
	}
	for name, o := range bad {
		if err := r.AddOwner(o); !errors.Is(err, ErrBadOwner) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if o, found := r.Owner("tasks.item"); !found || o.Type != "tasks.item" {
		t.Error("registered owner not found")
	}
	if _, found := r.Owner("nobody.here"); found {
		t.Error("unregistered owner found")
	}
	r.Freeze()
	if err := r.AddOwner(Owner{Type: "late", Module: "late", Class: phiguard.P0, Exists: exists, MayRead: ok, MayWrite: ok}); !errors.Is(err, ErrFrozen) {
		t.Errorf("frozen: %v", err)
	}
}

func TestOwnerIDPattern(t *testing.T) {
	for _, s := range []string{"a", "item-1", "A_b-9", string(make([]byte, 0)) + "x"} {
		if !ValidOwnerID(s) {
			t.Errorf("%q refused", s)
		}
	}
	long := make([]byte, 129)
	for i := range long {
		long[i] = 'a'
	}
	for _, s := range []string{"", "a b", "a/b", "a.b", "ä", string(long)} {
		if ValidOwnerID(s) {
			t.Errorf("%q allowed", s)
		}
	}
	f := newFixture(t, true)
	_, err := f.svc.Start(context.Background(), actor(admin, authz.RoleAdmin), start("bad id"))
	if codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("bad owner id: %v", err)
	}
}

func TestUnknownOwnerIsNotFound(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(admin, authz.RoleAdmin)
	in := start("rec-1")
	in.OwnerType = "nobody.here"
	if _, err := f.svc.Start(ctx, a, in); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("start: %v", err)
	}
	if _, err := f.svc.List(ctx, a, "nobody.here", "rec-1"); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("list: %v", err)
	}
	if _, err := f.svc.Put(ctx, a, Put{OwnerType: "nobody.here", OwnerID: "rec-1", Title: "SYNTH", ContentType: "application/pdf", Body: synthPDF}); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("put: %v", err)
	}
	if !f.has(t, ActionStart, OutcomeDenied) || !f.has(t, ActionList, OutcomeDenied) {
		t.Error("refusals not audited")
	}
}

func TestOwnerChecksAndRoles(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	f.missing["gone"], f.noWrite["locked"], f.noRead["hidden"] = true, true, true
	cases := []struct {
		name  string
		a     authz.Actor
		owner string
		want  phiguard.Code
	}{
		{"missing owner", actor(admin, authz.RoleAdmin), "gone", phiguard.ErrNotFound},
		{"owner refuses write", actor(admin, authz.RoleAdmin), "locked", phiguard.ErrForbidden},
		{"maintenance tech", actor(tech, authz.RoleMaintenanceTech), "rec-1", phiguard.ErrForbidden},
		{"vendor", actor(tech, authz.RoleVendor), "rec-1", phiguard.ErrForbidden},
		{"trainer the owner lets write", actor(tech, authz.RoleTrainer), "rec-1", ""},
		{"trainer the owner refuses", actor(tech, authz.RoleTrainer), "locked", phiguard.ErrForbidden},
		{"unknown role", actor(tech, "owner"), "rec-1", phiguard.ErrForbidden},
		{"no mfa", authz.Actor{TenantID: tID, UserID: admin, Role: authz.RoleAdmin}, "rec-1", phiguard.ErrForbidden},
		{"disabled", authz.Actor{TenantID: tID, UserID: admin, Role: authz.RoleAdmin, MFAVerified: true, Disabled: true}, "rec-1", phiguard.ErrForbidden},
		{"front desk", actor(desk, authz.RoleFrontDesk), "rec-1", ""},
		{"clinician", actor(clin, authz.RoleClinician), "rec-1", ""},
		{"admin", actor(admin, authz.RoleAdmin), "rec-1", ""},
	}
	for _, c := range cases {
		_, err := f.svc.Start(ctx, c.a, start(c.owner))
		if codeOf(err) != c.want {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := f.svc.List(ctx, actor(admin, authz.RoleAdmin), "synth.record", "hidden"); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("owner refuses read: %v", err)
	}
	// A maintenance tech the owner lets read may list.
	if _, err := f.svc.List(ctx, actor(tech, authz.RoleMaintenanceTech), "synth.record", "rec-1"); err != nil {
		t.Errorf("tech list: %v", err)
	}
}

func TestUploadFlowAndList(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	d, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil || d.Status() != Pending {
		t.Fatalf("start: %+v %v", d, err)
	}
	pending, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.List(ctx, a, "synth.record", "rec-1")
	if err != nil || len(list) != 0 {
		t.Fatalf("pending listed: %d %v", len(list), err)
	}
	// Someone else may not upload to a document they did not start.
	if _, err := f.upload(t, actor(clin, authz.RoleClinician), d); err == nil {
		t.Error("another user uploaded the file")
	}
	file, err := f.upload(t, a, d)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	got, err := f.svc.Get(ctx, a, d.ID)
	if err != nil || got.Status() != Ready || got.UploadID != file.ID {
		t.Fatalf("get: %+v %v", got, err)
	}
	list, err = f.svc.List(ctx, a, "synth.record", "rec-1")
	if err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Fatalf("list: %+v %v", list, err)
	}
	// The file reads through the core, audited.
	_, rc, err := f.files.Open(ctx, actor(clin, authz.RoleClinician), file.ID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != string(synthPDF) {
		t.Error("bytes differ")
	}
	if !f.has(t, ActionRead, OutcomeAllowed) || !f.has(t, ActionAttach, OutcomeAllowed) {
		t.Error("read or attach not audited")
	}
	// A pending document is hidden from anyone but its starter.
	if _, err := f.svc.Get(ctx, actor(clin, authz.RoleClinician), pending.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("pending shown to another: %v", err)
	}
	if err := f.svc.mayRead(ctx, a, pending.ID); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("pending file readable: %v", err)
	}
}

func TestAttachedRefusesMismatches(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(admin, authz.RoleAdmin)
	d, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	good := uploads.File{ID: "7e7e7e7e-0000-4000-8000-0000000000f1", TenantID: tID, Module: Name, Kind: UploadKind, Ref: d.ID,
		ContentType: d.ContentType, SHA256: d.SHA256, Size: d.Size, CreatedBy: admin}
	bad := map[string]func(*uploads.File){
		"module": func(x *uploads.File) { x.Module = "other" },
		"kind":   func(x *uploads.File) { x.Kind = "photo" },
		"ref":    func(x *uploads.File) { x.Ref = "7e7e7e7e-0000-4000-8000-0000000000f2" },
		"tenant": func(x *uploads.File) { x.TenantID = tID2 },
		"size":   func(x *uploads.File) { x.Size++ },
		"sha256": func(x *uploads.File) { x.SHA256 = sum([]byte("other")) },
		"type":   func(x *uploads.File) { x.ContentType = "image/png" },
		"id":     func(x *uploads.File) { x.ID = "not-a-uuid" },
	}
	for name, change := range bad {
		x := good
		change(&x)
		if err := f.svc.attached(ctx, a, d.ID, x); err == nil {
			t.Errorf("%s mismatch attached", name)
		}
	}
	if err := f.svc.attached(ctx, actor(desk, authz.RoleFrontDesk), d.ID, good); err == nil {
		t.Error("attached by someone other than the starter")
	}
	if got, _ := f.store.Get(ctx, tID, d.ID); got.Status() != Pending {
		t.Fatal("a mismatch changed the document")
	}
	if err := f.svc.attached(ctx, a, d.ID, good); err != nil {
		t.Fatalf("good file: %v", err)
	}
	if err := f.svc.attached(ctx, a, d.ID, good); err == nil {
		t.Error("attached twice")
	}
	if !f.has(t, ActionAttach, OutcomeDenied) {
		t.Error("mismatch not audited")
	}
}

func TestEraseIsAdminOnlyAndAudited(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(desk, authz.RoleFrontDesk)
	d, err := f.svc.Start(ctx, a, start("rec-1"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.upload(t, a, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []authz.Actor{a, actor(clin, authz.RoleClinician), actor(tech, authz.RoleMaintenanceTech)} {
		if err := f.svc.Erase(ctx, who, d.ID); codeOf(err) != phiguard.ErrForbidden {
			t.Errorf("%s erased: %v", who.Role, err)
		}
	}
	if !f.has(t, ActionErase, OutcomeDenied) {
		t.Error("refused erase not audited")
	}
	ad := actor(admin, authz.RoleAdmin)
	if err := f.svc.Erase(ctx, ad, d.ID); err != nil {
		t.Fatalf("erase: %v", err)
	}
	got, err := f.svc.Get(ctx, ad, d.ID)
	if err != nil || got.Status() != Erased || got.Title != ErasedTitle || got.ErasedBy != admin || got.ErasedAt == nil {
		t.Fatalf("erased: %+v %v", got, err)
	}
	if !f.has(t, ActionErase, OutcomeAllowed) || !f.has(t, uploads.ActionErase, OutcomeAllowed) {
		t.Error("erase not audited by both")
	}
	if _, _, err := f.files.Open(ctx, ad, file.ID); err == nil {
		t.Error("erased file still opens")
	}
	if list, _ := f.svc.List(ctx, ad, "synth.record", "rec-1"); len(list) != 0 {
		t.Error("erased document listed")
	}
	if err := f.svc.Erase(ctx, ad, d.ID); err != nil {
		t.Errorf("erase again: %v", err)
	}
	if err := f.svc.Erase(ctx, ad, "7e7e7e7e-0000-4000-8000-0000000000f9"); codeOf(err) != phiguard.ErrNotFound {
		t.Errorf("erase missing: %v", err)
	}
}

func TestPutComputesHashAndIsReady(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(clin, authz.RoleClinician)
	d, err := f.svc.Put(ctx, a, Put{OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH generated", ContentType: "application/pdf", Body: synthPDF})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if d.Status() != Ready || d.SHA256 != sum(synthPDF) || d.Size != int64(len(synthPDF)) || d.UploadID == "" {
		t.Fatalf("put document: %+v", d)
	}
	stored, _ := f.store.Get(ctx, tID, d.ID)
	if stored.UploadID != d.UploadID {
		t.Error("upload id not stored")
	}
	file, rc, err := f.files.Open(ctx, a, d.UploadID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = rc.Close()
	if file.Ref != d.ID || file.SHA256 != d.SHA256 {
		t.Error("sealed file does not match")
	}
	if !f.has(t, ActionPut, OutcomeAllowed) || !f.has(t, uploads.ActionSeal, OutcomeAllowed) {
		t.Error("put not audited")
	}
	// Bytes that are not what they claim are refused.
	if _, err := f.svc.Put(ctx, a, Put{OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH", ContentType: "image/png", Body: synthPDF}); codeOf(err) != phiguard.ErrInvalid {
		t.Errorf("sniff: %v", err)
	}
	if _, err := f.svc.Put(ctx, actor(tech, authz.RoleMaintenanceTech), Put{OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH", ContentType: "application/pdf", Body: synthPDF}); codeOf(err) != phiguard.ErrForbidden {
		t.Errorf("tech put: %v", err)
	}
}

func TestNilFilesRefused(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a := actor(admin, authz.RoleAdmin)
	if _, err := f.svc.Start(ctx, a, start("rec-1")); codeOf(err) != phiguard.ErrInternal {
		t.Errorf("start: %v", err)
	}
	if _, err := f.svc.Put(ctx, a, Put{OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH", ContentType: "application/pdf", Body: synthPDF}); codeOf(err) != phiguard.ErrInternal {
		t.Errorf("put: %v", err)
	}
	if !f.has(t, ActionStart, OutcomeError) {
		t.Error("refusal not audited")
	}
	// Set later, the path works.
	f.svc.SetFiles(nil)
	if _, err := f.svc.Start(ctx, a, start("rec-1")); codeOf(err) != phiguard.ErrInternal {
		t.Error("nil SetFiles enabled the path")
	}
}

func TestSettingsLimits(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := actor(admin, authz.RoleAdmin)
	big := start("rec-1")
	big.Size = DefaultMaxBytes + 1
	if _, err := f.svc.Start(ctx, a, big); codeOf(err) != phiguard.ErrInvalid {
		t.Errorf("over the default size: %v", err)
	}
	vid := start("rec-1")
	vid.ContentType = "video/mp4"
	if _, err := f.svc.Start(ctx, a, vid); codeOf(err) != phiguard.ErrInvalid {
		t.Errorf("type not allowed by default: %v", err)
	}
	if err := f.set.Set(ctx, tID, KeyTypes, "video/mp4, application/pdf, text/plain", admin, synthNow); err != nil {
		t.Fatal(err)
	}
	if err := f.set.Set(ctx, tID, KeyMaxBytes, strconv.Itoa(len(synthPDF)), admin, synthNow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Start(ctx, a, vid); err != nil {
		t.Errorf("type allowed by setting: %v", err)
	}
	png := start("rec-1")
	png.ContentType = "image/png"
	if _, err := f.svc.Start(ctx, a, png); codeOf(err) != phiguard.ErrInvalid {
		t.Errorf("type removed by setting: %v", err)
	}
	over := start("rec-1")
	over.Size++
	if _, err := f.svc.Start(ctx, a, over); codeOf(err) != phiguard.ErrInvalid {
		t.Errorf("over the set size: %v", err)
	}
	if got := ParseTypes("text/plain,,image/png,image/png"); len(got) != 1 || got[0] != "image/png" {
		t.Errorf("ParseTypes: %v", got)
	}
	r := settings.NewRegistry()
	if err := r.Register(Settings()...); err != nil {
		t.Errorf("settings do not register: %v", err)
	}
}

func TestValidate(t *testing.T) {
	at := synthNow
	good := Document{ID: tID, TenantID: tID, OwnerType: "synth.record", OwnerID: "rec-1", Title: "SYNTH", ContentType: "application/pdf",
		Size: 1, SHA256: sum(synthPDF), CreatedBy: admin, CreatedAt: synthNow, Synthetic: true}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Document){
		"owner_type":   func(d *Document) { d.OwnerType = "Synth" },
		"owner_id":     func(d *Document) { d.OwnerID = "a b" },
		"title":        func(d *Document) { d.Title = " " },
		"content_type": func(d *Document) { d.ContentType = "text/plain" },
		"size":         func(d *Document) { d.Size = 0 },
		"sha256":       func(d *Document) { d.SHA256 = "ABC" },
		"erased_by":    func(d *Document) { d.ErasedAt = &at },
		"synthetic":    func(d *Document) { d.Synthetic = false },
	}
	for field, change := range cases {
		d := good
		change(&d)
		if got, ok := IsFieldError(d.Validate()); !ok || got != field {
			t.Errorf("%s: got %v", field, d.Validate())
		}
	}
	erased := good
	erased.ErasedAt, erased.ErasedBy = &at, admin
	if got, _ := IsFieldError(erased.Validate()); got != "title" {
		t.Error("erased with its title kept is allowed")
	}
	erased.Title = ErasedTitle
	if err := erased.Validate(); err != nil {
		t.Error(err)
	}
}
