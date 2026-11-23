// Package msghttp is the messaging module's staff API, under /v1/messaging/
// (outside the core's reserved segments). Bodies are small JSON; no file
// bytes pass these routes: an attachment is declared here and its bytes go
// through the core's /v1/uploads routes with the module, kind and ref the
// answer gives. Errors are codes only.
package msghttp

import (
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/phiguard"
)

// PostBodyBytes is the body limit of the routes that carry a message: the
// longest body (10,000 characters at up to 4 bytes each, escaped) and five
// attachment declarations.
const PostBodyBytes = 64 << 10

// Routes are the staff routes over svc; none when svc is nil.
func Routes(svc *messaging.Service) []apihttp.Route {
	if svc == nil {
		return nil
	}
	h := &handlers{svc: svc}
	return []apihttp.Route{
		{Pattern: "GET /v1/messaging/conversations", Handler: h.list},
		{Pattern: "POST /v1/messaging/conversations", Handler: h.start, MaxBody: PostBodyBytes},
		{Pattern: "GET /v1/messaging/conversations/{id}", Handler: h.get},
		{Pattern: "POST /v1/messaging/conversations/{id}/messages", Handler: h.post, MaxBody: PostBodyBytes},
		{Pattern: "POST /v1/messaging/conversations/{id}/read", Handler: h.read},
		{Pattern: "POST /v1/messaging/conversations/{id}/close", Handler: h.close},
		{Pattern: "POST /v1/messaging/conversations/{id}/reopen", Handler: h.reopen},
		{Pattern: "GET /v1/messaging/unread", Handler: h.unread},
	}
}

type handlers struct{ svc *messaging.Service }

// JSON shapes.

// ConversationJSON is a conversation as the API shows it.
type ConversationJSON struct {
	ID            string     `json:"id"`
	CustomerID    string     `json:"customer_id"`
	Subject       string     `json:"subject"`
	Status        string     `json:"status"`
	CreatedByKind string     `json:"created_by_kind"`
	CreatedAt     time.Time  `json:"created_at"`
	LastMessageAt time.Time  `json:"last_message_at"`
	LastSeq       int        `json:"last_seq"`
	Unread        bool       `json:"unread"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
}

// AttachmentJSON is an attachment as the API shows it.
type AttachmentJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Status      string `json:"status"`
	UploadID    string `json:"upload_id,omitempty"`
}

// MessageJSON is a message as the API shows it.
type MessageJSON struct {
	ID          string           `json:"id"`
	Seq         int              `json:"seq"`
	Author      string           `json:"author"`
	AuthorID    string           `json:"author_id"`
	Body        string           `json:"body"`
	CreatedAt   time.Time        `json:"created_at"`
	Attachments []AttachmentJSON `json:"attachments"`
}

// UploadJSON tells the caller where to send one declared file.
type UploadJSON struct {
	AttachmentID string `json:"attachment_id"`
	Module       string `json:"module"`
	Kind         string `json:"kind"`
	Ref          string `json:"ref"`
}

// AttachmentIn is one declared file.
type AttachmentIn struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

func convJSON(c messaging.Conversation) ConversationJSON {
	return ConversationJSON{ID: c.ID, CustomerID: c.CustomerID, Subject: c.Subject, Status: c.Status, CreatedByKind: c.CreatedByKind,
		CreatedAt: c.CreatedAt, LastMessageAt: c.LastMessageAt, LastSeq: c.LastSeq, Unread: c.HasUnread, ClosedAt: c.ClosedAt}
}

func msgJSON(m messaging.Message) MessageJSON {
	atts := make([]AttachmentJSON, 0, len(m.Attachments))
	for _, a := range m.Attachments {
		atts = append(atts, AttachmentJSON{ID: a.ID, Name: a.Name, ContentType: a.ContentType, Size: a.Size, Status: a.Status, UploadID: a.UploadID})
	}
	return MessageJSON{ID: m.ID, Seq: m.Seq, Author: m.AuthorKind, AuthorID: m.AuthorID, Body: m.Body, CreatedAt: m.CreatedAt, Attachments: atts}
}

func uploadsJSON(refs []messaging.UploadRef) []UploadJSON {
	out := make([]UploadJSON, 0, len(refs))
	for _, r := range refs {
		out = append(out, UploadJSON{AttachmentID: r.AttachmentID, Module: r.Module, Kind: r.Kind, Ref: r.Ref})
	}
	return out
}

func attachmentsIn(in []AttachmentIn) []messaging.NewAttachment {
	out := make([]messaging.NewAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, messaging.NewAttachment{Name: a.Name, ContentType: a.ContentType, Size: a.Size, SHA256: a.SHA256})
	}
	return out
}

func badRequest(w http.ResponseWriter) {
	apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
}

// Handlers.

func (h *handlers) list(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	q := r.URL.Query()
	convs, err := h.svc.List(r.Context(), a, messaging.Filter{Status: q.Get("status"), CustomerID: q.Get("customer_id")})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	out := make([]ConversationJSON, 0, len(convs))
	for _, c := range convs {
		out = append(out, convJSON(c))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"conversations": out})
}

func (h *handlers) start(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var in struct {
		CustomerID  string         `json:"customer_id"`
		Subject     string         `json:"subject"`
		Body        string         `json:"body"`
		Attachments []AttachmentIn `json:"attachments"`
	}
	if !apihttp.DecodeJSON(w, r, &in, PostBodyBytes) {
		badRequest(w)
		return
	}
	c, m, refs, err := h.svc.Start(r.Context(), a, messaging.StartReq{CustomerID: in.CustomerID, Subject: in.Subject,
		Body: in.Body, Attachments: attachmentsIn(in.Attachments)})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"conversation": convJSON(c), "message": msgJSON(m), "uploads": uploadsJSON(refs)})
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, msgs, err := h.svc.Get(r.Context(), a, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	out := make([]MessageJSON, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, msgJSON(m))
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"conversation": convJSON(c), "messages": out})
}

func (h *handlers) post(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Body        string         `json:"body"`
		Attachments []AttachmentIn `json:"attachments"`
	}
	if !apihttp.DecodeJSON(w, r, &in, PostBodyBytes) {
		badRequest(w)
		return
	}
	m, refs, err := h.svc.Post(r.Context(), a, id, messaging.PostReq{Body: in.Body, Attachments: attachmentsIn(in.Attachments)})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, map[string]any{"message": msgJSON(m), "uploads": uploadsJSON(refs)})
}

func (h *handlers) read(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Seq int `json:"seq"`
	}
	if !apihttp.DecodeJSON(w, r, &in, apihttp.DefaultBodyBytes) {
		badRequest(w)
		return
	}
	if err := h.svc.MarkRead(r.Context(), a, id, in.Seq); err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h *handlers) setOpen(w http.ResponseWriter, r *http.Request, a authz.Actor, open bool) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := h.svc.SetOpen(r.Context(), a, id, open); err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (h *handlers) close(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	h.setOpen(w, r, a, false)
}

func (h *handlers) reopen(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	h.setOpen(w, r, a, true)
}

func (h *handlers) unread(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	n, err := h.svc.Unread(r.Context(), a)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]int{"count": n})
}
