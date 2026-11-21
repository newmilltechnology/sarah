package propapi

import (
	"net/http"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// --- documents over the core's upload path.

// DocumentUploadJSON is a started document and where its file goes: the
// caller sends the file to /v1/uploads with this module, kind and the
// document's id as the ref, and the same type, size and SHA-256.
type DocumentUploadJSON struct {
	DocumentJSON
	UploadModule string `json:"upload_module"`
	UploadKind   string `json:"upload_kind"`
	Ref          string `json:"ref"`
}

func (a *api) documentStart(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in struct {
		OwnerType   string `json:"owner_type"`
		OwnerID     string `json:"owner_id"`
		Title       string `json:"title"`
		Kind        string `json:"kind"`
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
		SHA256      string `json:"sha256"`
	}
	if !readJSON(w, r, smallBody, &in) {
		return
	}
	d, err := a.svc.StartDocument(r.Context(), actor, propsvc.DocumentStart{OwnerType: property.OwnerType(in.OwnerType),
		OwnerID: in.OwnerID, Title: in.Title, Kind: property.DocKind(in.Kind), ContentType: in.ContentType, Size: in.Size, SHA256: in.SHA256})
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, DocumentUploadJSON{DocumentJSON: documentJSON(d), UploadModule: propsvc.UploadModule,
		UploadKind: propsvc.KindDocument, Ref: d.ID})
}
