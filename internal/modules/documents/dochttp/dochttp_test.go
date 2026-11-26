package dochttp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

const (
	synthTenant = "7e7e7e7e-0000-4000-8000-000000000001"
	synthAdmin  = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthDesk   = "7e7e7e7e-0000-4000-8000-0000000000a2"
	synthTech   = "7e7e7e7e-0000-4000-8000-0000000000a4"
)

var synthPDF = []byte("%PDF-1.4\nSYNTH synthetic document\n%%EOF\n")

func actor(id string, role authz.Role) authz.Actor {
	return authz.Actor{TenantID: synthTenant, UserID: id, Role: role, MFAVerified: true}
}

type fixture struct {
	mux   *http.ServeMux
	svc   *documents.Service
	files *uploads.Service
}

// newFixture mounts the routes as the server does, with a fixed actor per
// request taken from the X-Synth-Role header.
func newFixture(t *testing.T) fixture {
	t.Helper()
	ok := func(context.Context, authz.Actor, string) error { return nil }
	reg := documents.NewRegistry()
	if err := reg.AddOwner(documents.Owner{Type: "synth.record", Module: "synth", Class: phiguard.P1, MayRead: ok, MayWrite: ok,
		Exists: func(_ context.Context, _, id string) error {
			if id == "gone" {
				return errors.New("no")
			}
			return nil
		}}); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC) }
	writer := audit.NewWriter(audit.NewMemoryStore())
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	blobs, err := uploads.NewBlobs(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, writer, now)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := documents.New(documents.Deps{Store: documents.NewMemoryStore(), Writer: writer, Owners: reg, Files: files, Clock: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := files.Register(svc.UploadKindDef()); err != nil {
		t.Fatal(err)
	}
	m := http.NewServeMux()
	actors := map[string]authz.Actor{"admin": actor(synthAdmin, authz.RoleAdmin), "desk": actor(synthDesk, authz.RoleFrontDesk),
		"tech": actor(synthTech, authz.RoleMaintenanceTech)}
	for _, r := range Routes(svc) {
		if !strings.Contains(r.Pattern, " /v1/documents") || r.MaxBody < 0 || r.MaxBody > 1<<20 {
			t.Fatalf("route not allowed: %s", r.Pattern)
		}
		h := r.Handler
		m.HandleFunc(r.Pattern, func(w http.ResponseWriter, req *http.Request) { h(w, req, actors[req.Header.Get("X-Synth-Role")]) })
	}
	return fixture{mux: m, svc: svc, files: files}
}

func do(t *testing.T, m *http.ServeMux, role, method, path string, body any, wantStatus int, out any) {
	t.Helper()
	rd := bytes.NewReader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("X-Synth-Role", role)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s as %s: status %d, want %d: %s", method, path, role, rec.Code, wantStatus, rec.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
}

func startBody(owner string) StartRequest {
	s := sha256.Sum256(synthPDF)
	return StartRequest{OwnerType: "synth.record", OwnerID: owner, Title: "SYNTH scan", ContentType: "application/pdf",
		Size: int64(len(synthPDF)), SHA256: hex.EncodeToString(s[:])}
}

func TestStartUploadListGetErase(t *testing.T) {
	f := newFixture(t)
	var started StartResponse
	do(t, f.mux, "desk", "POST", "/v1/documents", startBody("rec-1"), http.StatusCreated, &started)
	if started.UploadModule != "documents" || started.UploadKind != "file" || started.Ref != started.Document.ID ||
		started.Document.Status != "pending" || started.Document.UploadID != nil {
		t.Fatalf("start answer: %+v", started)
	}
	var list struct {
		Documents []DocumentJSON `json:"documents"`
	}
	do(t, f.mux, "desk", "GET", "/v1/documents?owner_type=synth.record&owner_id=rec-1", nil, http.StatusOK, &list)
	if list.Documents == nil || len(list.Documents) != 0 {
		t.Fatalf("pending listed or null list: %+v", list)
	}
	// The file goes up through the core's upload path.
	ctx := context.Background()
	a := actor(synthDesk, authz.RoleFrontDesk)
	up, err := f.files.Start(ctx, a, uploads.StartRequest{Module: started.UploadModule, Kind: started.UploadKind, Ref: started.Ref,
		ContentType: started.Document.ContentType, SHA256: started.Document.SHA256, Size: started.Document.Size})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.PutChunk(ctx, a, up, 0, synthPDF); err != nil {
		t.Fatal(err)
	}
	if _, err := f.files.Finish(ctx, a, up); err != nil {
		t.Fatal(err)
	}
	do(t, f.mux, "desk", "GET", "/v1/documents?owner_type=synth.record&owner_id=rec-1", nil, http.StatusOK, &list)
	if len(list.Documents) != 1 || list.Documents[0].Status != "ready" || list.Documents[0].UploadID == nil || *list.Documents[0].UploadID != up {
		t.Fatalf("list: %+v", list)
	}
	var got struct {
		Document DocumentJSON `json:"document"`
	}
	do(t, f.mux, "desk", "GET", "/v1/documents/"+started.Ref, nil, http.StatusOK, &got)
	if got.Document.ID != started.Ref || got.Document.ErasedAt != nil {
		t.Fatalf("get: %+v", got)
	}
	do(t, f.mux, "desk", "DELETE", "/v1/documents/"+started.Ref, nil, http.StatusForbidden, nil)
	do(t, f.mux, "admin", "DELETE", "/v1/documents/"+started.Ref, nil, http.StatusNoContent, nil)
	do(t, f.mux, "admin", "GET", "/v1/documents/"+started.Ref, nil, http.StatusOK, &got)
	if got.Document.Status != "erased" || got.Document.Title != documents.ErasedTitle || got.Document.ErasedBy == nil {
		t.Fatalf("erased: %+v", got)
	}
}

func TestErrorsAreCodes(t *testing.T) {
	f := newFixture(t)
	var e map[string]string
	do(t, f.mux, "tech", "POST", "/v1/documents", startBody("rec-1"), http.StatusForbidden, &e)
	if e["error"] != "forbidden" || len(e) != 1 {
		t.Errorf("error body: %v", e)
	}
	do(t, f.mux, "desk", "POST", "/v1/documents", startBody("gone"), http.StatusNotFound, nil)
	unknown := startBody("rec-1")
	unknown.OwnerType = "nobody.here"
	do(t, f.mux, "desk", "POST", "/v1/documents", unknown, http.StatusNotFound, nil)
	do(t, f.mux, "desk", "GET", "/v1/documents?owner_type=nobody.here&owner_id=rec-1", nil, http.StatusNotFound, nil)
	bad := startBody("rec-1")
	bad.SHA256 = "nope"
	do(t, f.mux, "desk", "POST", "/v1/documents", bad, http.StatusBadRequest, nil)
	do(t, f.mux, "desk", "POST", "/v1/documents", map[string]any{"owner_type": "synth.record", "extra": 1}, http.StatusBadRequest, nil)
	do(t, f.mux, "desk", "GET", "/v1/documents/not-a-uuid", nil, http.StatusNotFound, nil)
	do(t, f.mux, "desk", "GET", "/v1/documents/7e7e7e7e-0000-4000-8000-0000000000f9", nil, http.StatusNotFound, nil)
	do(t, f.mux, "admin", "DELETE", "/v1/documents/7e7e7e7e-0000-4000-8000-0000000000f9", nil, http.StatusNotFound, nil)
	// A body that is not JSON is refused.
	req := httptest.NewRequest("POST", "/v1/documents", strings.NewReader("owner_type=x"))
	req.Header.Set("X-Synth-Role", "desk")
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("form body: %d", rec.Code)
	}
}
