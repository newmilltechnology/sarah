//go:build !assembly || m_property

package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// A fake server for the document upload path: it checks the declared size
// and hash, stores chunks in order, and serves the file back.
type docServer struct {
	mu     sync.Mutex
	start  map[string]any
	chunks [][]byte
	types  []string
	done   bool
}

func (s *docServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer SYNTH-token-docs" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/property/documents/uploads":
		_ = json.Unmarshal(b, &s.start)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"d1","title":"SYNTH signed lease","upload_module":"property","upload_kind":"document","ref":"d1"}`)
	case r.Method == "POST" && r.URL.Path == "/v1/uploads":
		var in map[string]any
		_ = json.Unmarshal(b, &in)
		if in["ref"] != "d1" || in["kind"] != "document" || in["sha256"] != s.start["sha256"] {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"u1","chunk_bytes":4}`)
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/uploads/u1/chunks/"):
		s.chunks = append(s.chunks, b)
		s.types = append(s.types, r.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "POST" && r.URL.Path == "/v1/uploads/u1/finish":
		all := bytes.Join(s.chunks, nil)
		sum := sha256.Sum256(all)
		if hex.EncodeToString(sum[:]) != s.start["sha256"] {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.done = true
		_, _ = io.WriteString(w, `{"id":"u1"}`)
	case r.Method == "GET" && r.URL.Path == "/v1/uploads/u1" && s.done:
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(bytes.Join(s.chunks, nil))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not_found"}`)
	}
}

func TestUploadPropertyDocument(t *testing.T) {
	srv := &docServer{}
	c, _ := newClientForServer(t, srv)
	ctx := context.Background()
	data := []byte("%PDF-1.4 SYNTH lease pages")
	if _, err := c.UploadPropertyDocument(ctx, "lease", "l1", "SYNTH signed lease", "lease", "application/pdf", data); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("signed out: %v", err)
	}
	c.token = "SYNTH-token-docs"
	if _, err := c.UploadPropertyDocument(ctx, "lease", "l1", "x", "lease", "application/pdf", nil); err == nil {
		t.Error("empty document sent")
	}
	d, err := c.UploadPropertyDocument(ctx, "lease", "l1", "SYNTH signed lease", "lease", "application/pdf", data)
	if err != nil || d.ID != "d1" || d.UploadID != "u1" {
		t.Fatalf("upload %+v %v", d, err)
	}
	if len(srv.chunks) != (len(data)+3)/4 || srv.types[0] != "application/octet-stream" || srv.start["size"] != float64(len(data)) {
		t.Errorf("chunks %d types %v start %v", len(srv.chunks), srv.types, srv.start)
	}
	ct, body, err := c.OpenUpload(ctx, "u1")
	if err != nil || ct != "application/pdf" {
		t.Fatalf("open %q %v", ct, err)
	}
	got, _ := io.ReadAll(body)
	body.Close()
	if !bytes.Equal(got, data) {
		t.Error("read back differs")
	}
	var apiErr *APIError
	if _, _, err := c.OpenUpload(ctx, "nope"); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Errorf("missing upload: %v", err)
	}
}
