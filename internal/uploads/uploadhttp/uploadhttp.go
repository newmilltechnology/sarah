// Package uploadhttp is the upload path's HTTP surface, shared by the staff
// API (/v1/uploads) and the field workers' phone pages on the portal
// listener (/portal/field/uploads). The caller has already signed the
// request in and passes the actor; errors leave as a code only.
package uploadhttp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/uploads"
)

// Handler is one route, given the signed-in caller.
type Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// Route is a pattern and its handler.
type Route struct {
	Pattern string
	Handler Handler
}

// Deadlines per 1 MiB, longer than a server's usual 10s so a slow phone works.
const (
	ChunkReadTime  = 2 * time.Minute
	ChunkWriteTime = 2 * time.Minute
	startBodyBytes = 4096
)

// Routes returns the four upload routes under prefix (for example
// "/v1/uploads" or "/portal/field/uploads").
func Routes(svc *uploads.Service, prefix string) []Route {
	h := handlers{svc: svc}
	return []Route{
		{"POST " + prefix, h.start},
		{"PUT " + prefix + "/{id}/chunks/{n}", h.chunk},
		{"POST " + prefix + "/{id}/finish", h.finish},
		{"GET " + prefix + "/{id}", h.get},
	}
}

type handlers struct{ svc *uploads.Service }

type startBody struct {
	Module      string `json:"module"`
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

type startReply struct {
	ID         string `json:"id"`
	ChunkBytes int    `json:"chunk_bytes"`
}

type fileReply struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeCode(w http.ResponseWriter, status int, code phiguard.Code) {
	writeJSON(w, status, map[string]string{"error": string(code)})
}

// WriteError turns an upload error into a status and a code.
func WriteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, uploads.ErrTooLarge):
		writeCode(w, http.StatusRequestEntityTooLarge, phiguard.ErrInvalid)
	case errors.Is(err, uploads.ErrType):
		writeCode(w, http.StatusUnsupportedMediaType, phiguard.ErrInvalid)
	case errors.Is(err, uploads.ErrOrder):
		writeCode(w, http.StatusConflict, phiguard.ErrInvalid)
	default:
		code := phiguard.ClientOf(err).Code
		status := http.StatusInternalServerError
		switch code {
		case phiguard.ErrInvalid:
			status = http.StatusBadRequest
		case phiguard.ErrForbidden:
			status = http.StatusForbidden
		case phiguard.ErrNotFound:
			status = http.StatusNotFound
		case phiguard.ErrUnauthenticated:
			status = http.StatusUnauthorized
		}
		writeCode(w, status, code)
	}
}

func (h handlers) start(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body startBody
	if strings.TrimSpace(r.Header.Get("Content-Type")) != "application/json" {
		writeCode(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, startBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeCode(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := h.svc.Start(r.Context(), a, uploads.StartRequest{Module: body.Module, Kind: body.Kind, Ref: body.Ref,
		ContentType: body.ContentType, Size: body.Size, SHA256: body.SHA256})
	if err != nil {
		WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, startReply{ID: id, ChunkBytes: uploads.ChunkBytes})
}

func (h handlers) chunk(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		writeCode(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(ChunkReadTime))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploads.ChunkBytes))
	if err != nil {
		writeCode(w, http.StatusRequestEntityTooLarge, phiguard.ErrInvalid)
		return
	}
	if err := h.svc.PutChunk(r.Context(), a, r.PathValue("id"), n, data); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handlers) finish(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, err := h.svc.Finish(r.Context(), a, r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileReply{ID: f.ID, ContentType: f.ContentType, Size: f.Size, SHA256: f.SHA256})
}

// get streams the file as an attachment with its own type and nosniff, so a
// browser never runs it as a page.
func (h handlers) get(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	f, rd, err := h.svc.Open(r.Context(), a, r.PathValue("id"))
	if err != nil {
		WriteError(w, err)
		return
	}
	defer rd.Close()
	hd := w.Header()
	hd.Set("Content-Type", f.ContentType)
	hd.Set("Content-Length", strconv.FormatInt(f.Size, 10))
	hd.Set("Content-Disposition", `attachment; filename="`+f.ID+`"`)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	buf := make([]byte, uploads.ChunkBytes)
	for {
		k, err := rd.Read(buf)
		if k > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(ChunkWriteTime))
			if _, werr := w.Write(buf[:k]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
