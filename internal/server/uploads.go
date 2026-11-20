package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// The upload routes (internal/uploads), behind the same sign-in and MFA
// check as every data route. They mount only when DataDeps.Files is set and
// at least one module registered a kind.
func (s *server) uploadRoutes(mux *http.ServeMux) {
	d := s.deps.Data
	if d.Files == nil {
		return
	}
	for _, k := range d.Uploads {
		if err := d.Files.Register(k); err != nil {
			panic("server: upload kind not allowed")
		}
	}
	if len(d.Uploads) == 0 {
		return
	}
	mux.HandleFunc("POST /v1/uploads", s.withActor(s.handleUploadStart))
	mux.HandleFunc("PUT /v1/uploads/{id}/chunks/{n}", s.withActor(s.handleUploadChunk))
	mux.HandleFunc("POST /v1/uploads/{id}/finish", s.withActor(s.handleUploadFinish))
	mux.HandleFunc("GET /v1/uploads/{id}", s.withActor(s.handleUploadGet))
}

type uploadStartBody struct {
	Module      string `json:"module"`
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

type uploadStartReply struct {
	ID         string `json:"id"`
	ChunkBytes int    `json:"chunk_bytes"`
}

type uploadFileReply struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

func writeUploadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, uploads.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, phiguard.ErrInvalid)
	case errors.Is(err, uploads.ErrType):
		writeError(w, http.StatusUnsupportedMediaType, phiguard.ErrInvalid)
	case errors.Is(err, uploads.ErrOrder):
		writeError(w, http.StatusConflict, phiguard.ErrInvalid)
	default:
		writeServiceError(w, err)
	}
}

func (s *server) handleUploadStart(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body uploadStartBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := s.deps.Data.Files.Start(r.Context(), a, uploads.StartRequest{Module: body.Module, Kind: body.Kind, Ref: body.Ref,
		ContentType: body.ContentType, Size: body.Size, SHA256: body.SHA256})
	if err != nil {
		writeUploadError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, uploadStartReply{ID: id, ChunkBytes: uploads.ChunkBytes})
}

func (s *server) handleUploadChunk(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	// A 1 MiB chunk from a phone may take longer than the server's 10s.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(chunkReadTime))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploads.ChunkBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, phiguard.ErrInvalid)
		return
	}
	if err := s.deps.Data.Files.PutChunk(r.Context(), a, r.PathValue("id"), n, data); err != nil {
		writeUploadError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleUploadFinish(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, err := s.deps.Data.Files.Finish(r.Context(), a, r.PathValue("id"))
	if err != nil {
		writeUploadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, uploadFileReply{ID: f.ID, ContentType: f.ContentType, Size: f.Size, SHA256: f.SHA256})
}

// handleUploadGet streams the file. It is served as an attachment with its
// own type and nosniff, so a browser never runs it as a page.
func (s *server) handleUploadGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, rd, err := s.deps.Data.Files.Open(r.Context(), a, r.PathValue("id"))
	if err != nil {
		writeUploadError(w, err)
		return
	}
	defer rd.Close()
	h := w.Header()
	h.Set("Content-Type", f.ContentType)
	h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
	h.Set("Content-Disposition", `attachment; filename="`+f.ID+`"`)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	// A large file outlasts the server's 10s write timeout: each 1 MiB gets
	// its own deadline instead.
	rc := http.NewResponseController(w)
	buf := make([]byte, uploads.ChunkBytes)
	for {
		k, err := rd.Read(buf)
		if k > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(chunkWriteTime))
			if _, werr := w.Write(buf[:k]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

const (
	chunkReadTime  = 2 * time.Minute
	chunkWriteTime = 2 * time.Minute
)
