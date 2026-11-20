package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/uploads"
)

func TestUploadRoutesWalk(t *testing.T) {
	f := newFixture(t)
	blobs, err := uploads.NewBlobs(t.TempDir(), f.fieldKey)
	if err != nil {
		t.Fatal(err)
	}
	files, err := uploads.New(uploads.NewMemoryStore(), blobs, audit.NewWriter(f.auditStore), f.clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context, authz.Actor, string) error { return nil }
	var attached int
	f.handler = New(Deps{
		Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now),
		Audit: audit.NewWriter(f.auditStore), Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now,
		Data: DataDeps{Files: files, Uploads: []uploads.Kind{{Module: "synthmodule", Name: "scan", MaxBytes: 4 << 20,
			Types: []string{"application/pdf"}, MayUpload: allow, MayRead: allow,
			Attached: func(context.Context, authz.Actor, string, uploads.File) error { attached++; return nil }}}},
	})
	tok := loginVerified(t, f, tenantID, adminEmail)

	data := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("SYNTH page\n"), 120000)...) // a little over 1 MiB
	h := sha256.Sum256(data)
	start := map[string]any{"module": "synthmodule", "kind": "scan", "ref": "SYNTH-ref", "content_type": "application/pdf",
		"size": len(data), "sha256": hex.EncodeToString(h[:])}
	assertStatus(t, call(t, f, http.MethodPost, "/v1/uploads", "", start), http.StatusUnauthorized)
	rec := call(t, f, http.MethodPost, "/v1/uploads", tok, start)
	assertStatus(t, rec, http.StatusCreated)
	var st struct {
		ID         string `json:"id"`
		ChunkBytes int    `json:"chunk_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.ChunkBytes != uploads.ChunkBytes {
		t.Fatalf("start = %s", rec.Body.String())
	}
	put := func(n int, b []byte) int {
		return do(f.handler, http.MethodPut, "/v1/uploads/"+st.ID+"/chunks/"+string(rune('0'+n)), b, "application/octet-stream", tok).Code
	}
	if code := put(1, data[uploads.ChunkBytes:]); code != http.StatusConflict {
		t.Fatalf("out of order = %d", code)
	}
	if code := put(0, data[:uploads.ChunkBytes]); code != http.StatusNoContent {
		t.Fatalf("chunk 0 = %d", code)
	}
	if code := put(1, data[uploads.ChunkBytes:]); code != http.StatusNoContent {
		t.Fatalf("chunk 1 = %d", code)
	}
	assertStatus(t, call(t, f, http.MethodPost, "/v1/uploads/"+st.ID+"/finish", tok, nil), http.StatusOK)
	if attached != 1 {
		t.Fatal("the module was not told")
	}
	rec = call(t, f, http.MethodGet, "/v1/uploads/"+st.ID, tok, nil)
	assertStatus(t, rec, http.StatusOK)
	if !bytes.Equal(rec.Body.Bytes(), data) || rec.Header().Get("Content-Type") != "application/pdf" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d bytes, headers %v", rec.Body.Len(), rec.Header())
	}
	start["content_type"] = "text/html"
	assertStatus(t, call(t, f, http.MethodPost, "/v1/uploads", tok, start), http.StatusUnsupportedMediaType)
	start["content_type"], start["size"] = "application/pdf", 5<<20
	assertStatus(t, call(t, f, http.MethodPost, "/v1/uploads", tok, start), http.StatusRequestEntityTooLarge)
}

// Without a kind, there is no upload route at all.
func TestNoUploadRoutesWithoutKinds(t *testing.T) {
	f := newFixture(t)
	tok := loginVerified(t, f, tenantID, adminEmail)
	assertStatus(t, call(t, f, http.MethodPost, "/v1/uploads", tok, map[string]string{}), http.StatusNotFound)
}
