// Package dochttp is the documents module's staff routes, under
// /v1/documents. JSON in and out through internal/apihttp; errors are a
// code only. A document's bytes go up and come down through the core's
// /v1/uploads routes, with the module, kind and ref a start answers.
package dochttp

import (
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/documents"
	"newmill-platform/internal/phiguard"
)

// Routes returns the module's routes over svc.
func Routes(svc *documents.Service) []apihttp.Route {
	a := &api{svc: svc}
	return []apihttp.Route{
		{Pattern: "POST /v1/documents", Handler: a.start, MaxBody: apihttp.DefaultBodyBytes},
		{Pattern: "GET /v1/documents", Handler: a.list},
		{Pattern: "GET /v1/documents/{id}", Handler: a.get},
		{Pattern: "DELETE /v1/documents/{id}", Handler: a.erase},
	}
}

type api struct{ svc *documents.Service }

// DocumentJSON is a document's metadata.
type DocumentJSON struct {
	ID          string     `json:"id"`
	OwnerType   string     `json:"owner_type"`
	OwnerID     string     `json:"owner_id"`
	Title       string     `json:"title"`
	ContentType string     `json:"content_type"`
	Size        int64      `json:"size"`
	SHA256      string     `json:"sha256"`
	Status      string     `json:"status"`
	UploadID    *string    `json:"upload_id"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	ErasedBy    *string    `json:"erased_by"`
	ErasedByJob *string    `json:"erased_by_job"`
	ErasedAt    *time.Time `json:"erased_at"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func documentJSON(d documents.Document) DocumentJSON {
	return DocumentJSON{ID: d.ID, OwnerType: d.OwnerType, OwnerID: d.OwnerID, Title: d.Title, ContentType: d.ContentType,
		Size: d.Size, SHA256: d.SHA256, Status: string(d.Status()), UploadID: optional(d.UploadID), CreatedBy: d.CreatedBy,
		CreatedAt: d.CreatedAt.UTC(), ErasedBy: optional(d.ErasedBy), ErasedByJob: optional(d.ErasedByJob), ErasedAt: d.ErasedAt}
}

// StartRequest is the body of POST /v1/documents.
type StartRequest struct {
	OwnerType   string `json:"owner_type"`
	OwnerID     string `json:"owner_id"`
	Title       string `json:"title"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

// StartResponse is the answer to a start: the pending document, and where
// its file goes on the core's upload path.
type StartResponse struct {
	Document     DocumentJSON `json:"document"`
	UploadModule string       `json:"upload_module"`
	UploadKind   string       `json:"upload_kind"`
	Ref          string       `json:"ref"`
}

func (a *api) start(w http.ResponseWriter, r *http.Request, act authz.Actor) {
	var in StartRequest
	if !apihttp.DecodeJSON(w, r, &in, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	d, err := a.svc.Start(r.Context(), act, documents.Start{OwnerType: in.OwnerType, OwnerID: in.OwnerID, Title: in.Title,
		ContentType: in.ContentType, Size: in.Size, SHA256: in.SHA256})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, StartResponse{Document: documentJSON(d), UploadModule: documents.Name,
		UploadKind: documents.UploadKind, Ref: d.ID})
}

func (a *api) list(w http.ResponseWriter, r *http.Request, act authz.Actor) {
	q := r.URL.Query()
	docs, err := a.svc.List(r.Context(), act, q.Get("owner_type"), q.Get("owner_id"))
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	out := make([]DocumentJSON, 0, len(docs))
	for _, d := range docs {
		out = append(out, documentJSON(d))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"documents": out})
}

func (a *api) get(w http.ResponseWriter, r *http.Request, act authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	d, err := a.svc.Get(r.Context(), act, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"document": documentJSON(d)})
}

func (a *api) erase(w http.ResponseWriter, r *http.Request, act authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := a.svc.Erase(r.Context(), act, id); err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}
