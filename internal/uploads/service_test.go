package uploads

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

type fixture struct {
	svc      *Service
	store    *MemoryStore
	audits   *audit.MemoryStore
	dir      string
	key      []byte
	a, other authz.Actor
	attached []File
	denyRead bool
	now      time.Time
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), audits: audit.NewMemoryStore(), dir: t.TempDir(), key: make([]byte, 32), now: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)}
	if _, err := rand.Read(f.key); err != nil {
		t.Fatal(err)
	}
	tenant := newID(t)
	f.a = authz.Actor{TenantID: tenant, UserID: newID(t), Role: authz.RoleMaintenanceTech, MFAVerified: true}
	f.other = authz.Actor{TenantID: tenant, UserID: newID(t), Role: authz.RoleMaintenanceTech, MFAVerified: true}
	blobs, err := NewBlobs(f.dir, f.key)
	if err != nil {
		t.Fatal(err)
	}
	f.svc, err = New(f.store, blobs, audit.NewWriter(f.audits), func() time.Time { return f.now })
	if err != nil {
		t.Fatal(err)
	}
	err = f.svc.Register(Kind{Module: "property", Name: "request_photo", MaxBytes: 4 << 20, Types: []string{"image/jpeg", "video/mp4"},
		MayUpload: func(ctx context.Context, a authz.Actor, ref string) error {
			if ref == "SYNTH-closed" {
				return errors.New("closed")
			}
			return nil
		},
		MayRead: func(ctx context.Context, a authz.Actor, ref string) error {
			if f.denyRead {
				return errors.New("no")
			}
			return nil
		},
		Attached: func(ctx context.Context, a authz.Actor, ref string, file File) error {
			f.attached = append(f.attached, file)
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// jpeg returns n bytes that start like a JPEG.
func jpeg(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	copy(b, []byte{0xFF, 0xD8, 0xFF, 0xE0})
	return b
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (f *fixture) send(t *testing.T, a authz.Actor, id string, data []byte) {
	t.Helper()
	for n := 0; n < Chunks(int64(len(data))); n++ {
		end := (n + 1) * ChunkBytes
		if end > len(data) {
			end = len(data)
		}
		if err := f.svc.PutChunk(context.Background(), a, id, n, data[n*ChunkBytes:end]); err != nil {
			t.Fatalf("chunk %d: %v", n, err)
		}
	}
}

func TestUploadRoundTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := jpeg(t, 2*ChunkBytes+12345)
	id, err := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-req-1", ContentType: "image/jpeg", Size: int64(len(data)), SHA256: sum(data)})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, f.a, id, data[:ChunkBytes])
	// A resend of the last chunk is fine; skipping ahead is not.
	if err := f.svc.PutChunk(ctx, f.a, id, 0, data[:ChunkBytes]); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if err := f.svc.PutChunk(ctx, f.a, id, 2, data[2*ChunkBytes:]); !errors.Is(err, ErrOrder) {
		t.Fatalf("skip = %v", err)
	}
	if err := f.svc.PutChunk(ctx, f.other, id, 1, data[ChunkBytes:2*ChunkBytes]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's upload = %v", err)
	}
	if _, err := f.svc.Finish(ctx, f.a, id); !errors.Is(err, ErrOrder) {
		t.Fatalf("early finish = %v", err)
	}
	for n := 1; n <= 2; n++ {
		end := (n + 1) * ChunkBytes
		if end > len(data) {
			end = len(data)
		}
		if err := f.svc.PutChunk(ctx, f.a, id, n, data[n*ChunkBytes:end]); err != nil {
			t.Fatal(err)
		}
	}
	file, err := f.svc.Finish(ctx, f.a, id)
	if err != nil || file.Size != int64(len(data)) || len(f.attached) != 1 {
		t.Fatalf("finish = %+v, %v", file, err)
	}
	// On disk every chunk is sealed: no plaintext run survives.
	for n := 0; n < 3; n++ {
		raw, err := os.ReadFile(filepath.Join(f.dir, f.a.TenantID, id, string(rune('0'+n))))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, data[n*ChunkBytes+100:n*ChunkBytes+164]) {
			t.Fatal("a chunk is stored in the clear")
		}
	}
	_, rd, err := f.svc.Open(ctx, f.other, id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rd)
	rd.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back %d bytes, %v", len(got), err)
	}
	f.denyRead = true
	if _, _, err := f.svc.Open(ctx, f.other, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("denied read = %v", err)
	}
	var actions []string
	evs, _ := f.audits.All(ctx, f.a.TenantID)
	for _, e := range evs {
		actions = append(actions, e.Action+":"+e.Outcome)
		if e.ObjectID != id || e.ObjectType != ObjectType {
			t.Errorf("audit row %+v", e)
		}
	}
	if want := "upload.start:allowed upload.finish:allowed upload.read:allowed upload.read:denied"; strings.Join(actions, " ") != want {
		t.Errorf("audit = %v", actions)
	}
}

func TestUploadRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := jpeg(t, 1000)
	ok := StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-req", ContentType: "image/jpeg", Size: 1000, SHA256: sum(data)}
	for name, mut := range map[string]func(*StartRequest){
		"unknown kind": func(r *StartRequest) { r.Kind = "SYNTH" },
		"bad ref":      func(r *StartRequest) { r.Ref = "../x" },
		"bad sha":      func(r *StartRequest) { r.SHA256 = "abc" },
		"too large":    func(r *StartRequest) { r.Size = 5 << 20 },
		"type":         func(r *StartRequest) { r.ContentType = "application/pdf" },
		"zero":         func(r *StartRequest) { r.Size = 0 },
	} {
		r := ok
		mut(&r)
		if _, err := f.svc.Start(ctx, f.a, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	closed := ok
	closed.Ref = "SYNTH-closed"
	if _, err := f.svc.Start(ctx, f.a, closed); !errors.Is(err, ErrForbidden) {
		t.Errorf("module refusal = %v", err)
	}
	noMFA := f.a
	noMFA.MFAVerified = false
	if _, err := f.svc.Start(ctx, noMFA, ok); !errors.Is(err, ErrForbidden) {
		t.Errorf("no MFA = %v", err)
	}
	// Declared a JPEG, sent something else.
	id, err := f.svc.Start(ctx, f.a, ok)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte("%PDF-"), data[5:]...)
	if err := f.svc.PutChunk(ctx, f.a, id, 0, bad); !errors.Is(err, ErrType) {
		t.Fatalf("sniff = %v", err)
	}
	if err := f.svc.PutChunk(ctx, f.a, id, 0, data); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after abandon = %v", err)
	}
	// Wrong hash: the bytes are dropped and nothing is attached.
	id, err = f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-req", ContentType: "image/jpeg", Size: 1000, SHA256: sum([]byte("SYNTH"))})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, f.a, id, data)
	if _, err := f.svc.Finish(ctx, f.a, id); !errors.Is(err, ErrMismatch) {
		t.Fatalf("mismatch = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, f.a.TenantID, id)); !os.IsNotExist(err) {
		t.Error("a mismatched upload's chunks are still on disk")
	}
	if len(f.attached) != 0 {
		t.Error("a refused file was attached")
	}
}

func TestSweepAbandonsStale(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := jpeg(t, 10)
	id, err := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-req", ContentType: "image/jpeg", Size: 10, SHA256: sum(data)})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, f.a, id, data)
	if n, _ := f.svc.Sweep(ctx, f.a.TenantID); n != 0 {
		t.Fatalf("swept a fresh upload")
	}
	f.now = f.now.Add(StaleAfter + time.Minute)
	if n, err := f.svc.Sweep(ctx, f.a.TenantID); n != 1 || err != nil {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if _, err := f.svc.Finish(ctx, f.a, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finish after sweep = %v", err)
	}
}

func TestSniff(t *testing.T) {
	ftyp := func(brand string) []byte { return append([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p'}, []byte(brand)...) }
	cases := []struct {
		ct   string
		head []byte
		want bool
	}{
		{"image/jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE1}, true},
		{"image/png", []byte("\x89PNG\r\n\x1a\n...."), true},
		{"application/pdf", []byte("%PDF-1.7"), true},
		{"video/mp4", ftyp("isom"), true},
		{"video/quicktime", ftyp("qt  "), true},
		{"image/heic", ftyp("heic"), true},
		{"video/mp4", ftyp("heic"), false},
		{"image/jpeg", []byte("%PDF-"), false},
		{"text/html", []byte("<html>"), false},
	}
	for _, c := range cases {
		if got := Sniff(c.ct, c.head); got != c.want {
			t.Errorf("Sniff(%s, %q) = %v", c.ct, c.head, got)
		}
	}
}

func TestRegisterRefusesBadKinds(t *testing.T) {
	f := newFixture(t)
	good := Kind{Module: "property", Name: "invoice", MaxBytes: 1 << 20, Types: []string{"application/pdf"},
		MayUpload: func(context.Context, authz.Actor, string) error { return nil },
		MayRead:   func(context.Context, authz.Actor, string) error { return nil },
		Attached:  func(context.Context, authz.Actor, string, File) error { return nil }}
	if err := f.svc.Register(good); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Register(good); !errors.Is(err, ErrBadKind) {
		t.Error("a repeated kind was accepted")
	}
	for name, mut := range map[string]func(*Kind){
		"type":    func(k *Kind) { k.Name, k.Types = "a", []string{"text/html"} },
		"size":    func(k *Kind) { k.Name, k.MaxBytes = "b", MaxFile+1 },
		"no hook": func(k *Kind) { k.Name, k.MayRead = "c", nil },
		"name":    func(k *Kind) { k.Name = "Bad-Name" },
	} {
		k := good
		mut(&k)
		if err := f.svc.Register(k); !errors.Is(err, ErrBadKind) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEraseBySystemJobOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := jpeg(t, 10)
	id, err := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-req", ContentType: "image/jpeg", Size: 10, SHA256: sum(data)})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, f.a, id, data)
	if _, err := f.svc.Finish(ctx, f.a, id); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Erase(ctx, authz.SystemJob{}, f.a.TenantID, id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unnamed job = %v", err)
	}
	job := authz.SystemJob{Name: "property_lease_end"}
	if err := f.svc.Erase(ctx, job, f.a.TenantID, id); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Erase(ctx, job, f.a.TenantID, id); err != nil {
		t.Fatalf("second erase = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, f.a.TenantID, id)); !os.IsNotExist(err) {
		t.Error("an erased file's chunks are still on disk")
	}
	if _, _, err := f.svc.Open(ctx, f.a, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("open after erase = %v", err)
	}
	evs, _ := f.audits.All(ctx, f.a.TenantID)
	var erased int
	for _, e := range evs {
		if e.Action == ActionErase {
			erased++
			if e.ActorUserID != "" || e.Source != job.Source() {
				t.Errorf("erase row %+v", e)
			}
		}
	}
	if erased != 1 {
		t.Errorf("erase audited %d times", erased)
	}
}

func TestSealServerMadeFile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	body := jpeg(t, ChunkBytes+10)
	job := authz.SystemJob{Name: "synthmodule.pdf"}
	if _, err := f.svc.Seal(ctx, authz.SystemJob{}, f.a.TenantID, "property", "request_photo", "SYNTH-ref", "image/jpeg", body); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unnamed job = %v", err)
	}
	if _, err := f.svc.Seal(ctx, job, f.a.TenantID, "property", "request_photo", "SYNTH-ref", "image/jpeg", []byte("%PDF-x")); !errors.Is(err, ErrType) {
		t.Fatalf("wrong bytes = %v", err)
	}
	file, err := f.svc.Seal(ctx, job, f.a.TenantID, "property", "request_photo", "SYNTH-ref", "image/jpeg", body)
	if err != nil || file.Size != int64(len(body)) || file.SHA256 != sum(body) || file.CreatedBy != "" {
		t.Fatalf("seal = %+v, %v", file, err)
	}
	_, rd, err := f.svc.Open(ctx, f.a, file.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rd)
	rd.Close()
	if !bytes.Equal(got, body) {
		t.Fatal("sealed file reads back differently")
	}
	if len(f.attached) != 0 {
		t.Error("Seal called Attached")
	}
}

// A record deleted while its file is still coming in: EraseRef takes the
// pending upload too, and the uploader's Finish then fails with no bytes
// left on disk.
func TestEraseRefTakesPendingUploads(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	data := jpeg(t, 10)
	pending, err := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-owner", ContentType: "image/jpeg", Size: 10, SHA256: sum(data)})
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, f.a, pending, data)
	done, _ := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-owner", ContentType: "image/jpeg", Size: 10, SHA256: sum(data)})
	f.send(t, f.a, done, data)
	if _, err := f.svc.Finish(ctx, f.a, done); err != nil {
		t.Fatal(err)
	}
	other, _ := f.svc.Start(ctx, f.a, StartRequest{Module: "property", Kind: "request_photo", Ref: "SYNTH-other", ContentType: "image/jpeg", Size: 10, SHA256: sum(data)})
	job := authz.SystemJob{Name: "documents"}
	if _, err := f.svc.EraseRef(ctx, authz.SystemJob{}, f.a.TenantID, "property", "request_photo", "SYNTH-owner"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unnamed job = %v", err)
	}
	n, err := f.svc.EraseRef(ctx, job, f.a.TenantID, "property", "request_photo", "SYNTH-owner")
	if err != nil || n != 2 {
		t.Fatalf("erase ref = %d, %v", n, err)
	}
	if _, err := f.svc.Finish(ctx, f.a, pending); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finish after erase = %v", err)
	}
	for _, id := range []string{pending, done} {
		if _, err := os.Stat(filepath.Join(f.dir, f.a.TenantID, id)); !os.IsNotExist(err) {
			t.Errorf("%s: bytes left on disk", id)
		}
	}
	if r, _ := f.store.Get(ctx, f.a.TenantID, other); r.Status != StatusPending {
		t.Error("an upload under another ref was touched")
	}
	if n, _ := f.svc.EraseRef(ctx, job, f.a.TenantID, "property", "request_photo", "SYNTH-owner"); n != 0 {
		t.Errorf("second erase took %d", n)
	}
}
