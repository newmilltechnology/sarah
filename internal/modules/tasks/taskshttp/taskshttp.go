// Package taskshttp is the tasks module's staff and assignee routes, under
// /v1/tasks. JSON in and out through internal/apihttp; errors are a code
// only. Requester calls have no route: a layer's portal calls the service.
package taskshttp

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/tasks"
	"newmill-platform/internal/modules/tasks/taskssvc"
	"newmill-platform/internal/phiguard"
)

// Body limits: a small JSON body, and one with a comment or details.
const (
	smallBody = apihttp.DefaultBodyBytes
	textBody  = 16 << 10
)

// Deps is what the routes need.
type Deps struct{ Tasks *taskssvc.Service }

type api struct{ svc *taskssvc.Service }

// Routes returns the module's routes.
func Routes(d Deps) []apihttp.Route {
	a := &api{svc: d.Tasks}
	return []apihttp.Route{
		{Pattern: "GET /v1/tasks/owners", Handler: a.ownersList},
		{Pattern: "GET /v1/tasks/items", Handler: a.itemsList},
		{Pattern: "POST /v1/tasks/items", Handler: a.itemOpen, MaxBody: textBody},
		{Pattern: "GET /v1/tasks/items/{id}", Handler: a.itemGet},
		{Pattern: "POST /v1/tasks/items/{id}/move", Handler: a.itemMove, MaxBody: textBody},
		{Pattern: "POST /v1/tasks/items/{id}/approve", Handler: a.itemApprove},
		{Pattern: "POST /v1/tasks/items/{id}/decline", Handler: a.itemDecline},
		{Pattern: "POST /v1/tasks/items/{id}/assign", Handler: a.itemAssign},
		{Pattern: "GET /v1/tasks/items/{id}/comments", Handler: a.commentsList},
		{Pattern: "POST /v1/tasks/items/{id}/comments", Handler: a.commentAdd, MaxBody: textBody},
		{Pattern: "GET /v1/tasks/vendors", Handler: a.vendorsList},
		{Pattern: "POST /v1/tasks/vendors", Handler: a.vendorCreate},
		{Pattern: "POST /v1/tasks/vendors/{id}", Handler: a.vendorUpdate},
		{Pattern: "GET /v1/tasks/vendors/{id}/members", Handler: a.membersList},
		{Pattern: "POST /v1/tasks/vendors/{id}/members", Handler: a.memberAdd},
		{Pattern: "POST /v1/tasks/members/{id}/remove", Handler: a.memberRemove},
		{Pattern: "GET /v1/tasks/mine", Handler: a.mineList},
		{Pattern: "GET /v1/tasks/mine/{id}", Handler: a.mineGet},
		{Pattern: "POST /v1/tasks/mine/{id}/move", Handler: a.mineMove},
		{Pattern: "GET /v1/tasks/mine/{id}/comments", Handler: a.mineComments},
		{Pattern: "POST /v1/tasks/mine/{id}/comments", Handler: a.mineComment, MaxBody: textBody},
	}
}

func bad(w http.ResponseWriter) { apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid) }

// --- JSON shapes.

// ItemJSON is a work item.
type ItemJSON struct {
	ID               string     `json:"id"`
	OwnerType        string     `json:"owner_type"`
	OwnerID          string     `json:"owner_id"`
	Category         string     `json:"category"`
	Title            string     `json:"title"`
	Details          string     `json:"details"`
	Priority         string     `json:"priority"`
	Emergency        bool       `json:"emergency"`
	Status           string     `json:"status"`
	DueAt            *time.Time `json:"due_at,omitempty"`
	ScheduledFor     *time.Time `json:"scheduled_for,omitempty"`
	ClosedAt         *time.Time `json:"closed_at,omitempty"`
	AssigneeUserID   string     `json:"assignee_user_id,omitempty"`
	AssigneeVendorID string     `json:"assignee_vendor_id,omitempty"`
	RequesterKind    string     `json:"requester_kind,omitempty"`
	RequesterID      string     `json:"requester_id,omitempty"`
	DeclineReason    string     `json:"decline_reason,omitempty"`
	CreatedBy        string     `json:"created_by,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func itemJSON(it tasks.Item) ItemJSON {
	return ItemJSON{ID: it.ID, OwnerType: it.OwnerType, OwnerID: it.OwnerID, Category: it.Category, Title: it.Title,
		Details: it.Details, Priority: string(it.Priority), Emergency: it.Emergency, Status: string(it.Status), DueAt: it.DueAt,
		ScheduledFor: it.ScheduledFor, ClosedAt: it.ClosedAt, AssigneeUserID: it.AssigneeUserID, AssigneeVendorID: it.AssigneeVendorID,
		RequesterKind: string(it.Requester.Kind), RequesterID: it.Requester.ID, DeclineReason: it.DeclineReason,
		CreatedBy: it.CreatedBy, CreatedAt: it.CreatedAt, UpdatedAt: it.UpdatedAt}
}

// CommentJSON is a staff view of a comment.
type CommentJSON struct {
	ID           string     `json:"id"`
	AuthorUserID string     `json:"author_user_id,omitempty"`
	ByRequester  bool       `json:"by_requester"`
	Body         string     `json:"body"`
	Shared       bool       `json:"shared"`
	ErasedAt     *time.Time `json:"erased_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

func commentJSON(c tasks.Comment) CommentJSON {
	return CommentJSON{ID: c.ID, AuthorUserID: c.AuthorUserID, ByRequester: c.AuthorUserID == "", Body: c.Body,
		Shared: c.Shared, ErasedAt: c.ErasedAt, CreatedAt: c.CreatedAt}
}

// VendorJSON is a vendor.
type VendorJSON struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Trade     string    `json:"trade"`
	Phone     string    `json:"phone"`
	Email     string    `json:"email"`
	Archived  bool      `json:"archived"`
	CreatedAt time.Time `json:"created_at"`
}

func vendorJSON(v tasks.Vendor) VendorJSON {
	return VendorJSON{ID: v.ID, Name: v.Name, Trade: v.Trade, Phone: v.Phone, Email: v.Email, Archived: v.Archived, CreatedAt: v.CreatedAt}
}

// AssignedJSON is an item as its assignee sees it.
type AssignedJSON struct {
	ID           string     `json:"id"`
	OwnerType    string     `json:"owner_type"`
	Category     string     `json:"category"`
	Title        string     `json:"title"`
	Details      string     `json:"details"`
	Priority     string     `json:"priority"`
	Emergency    bool       `json:"emergency"`
	Status       string     `json:"status"`
	DueAt        *time.Time `json:"due_at,omitempty"`
	ScheduledFor *time.Time `json:"scheduled_for,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	PlaceLabel   string     `json:"place_label"`
	Street       string     `json:"street"`
	City         string     `json:"city"`
	Region       string     `json:"region,omitempty"`
	PostalCode   string     `json:"postal_code,omitempty"`
	AssignedToMe bool       `json:"assigned_to_me"`
}

func assignedJSON(v taskssvc.Assigned) AssignedJSON {
	return AssignedJSON{ID: v.ID, OwnerType: v.OwnerType, Category: v.Category, Title: v.Title, Details: v.Details,
		Priority: string(v.Priority), Emergency: v.Emergency, Status: string(v.Status), DueAt: v.DueAt, ScheduledFor: v.ScheduledFor,
		CreatedAt: v.CreatedAt, PlaceLabel: v.Place.Label, Street: v.Place.Street, City: v.Place.City, Region: v.Place.Region,
		PostalCode: v.Place.PostalCode, AssignedToMe: v.AssignedToMe}
}

// AssignedCommentJSON is a comment as an assignee sees it.
type AssignedCommentJSON struct {
	ID          string    `json:"id"`
	ByRequester bool      `json:"by_requester"`
	ByMe        bool      `json:"by_me"`
	Body        string    `json:"body"`
	Shared      bool      `json:"shared"`
	CreatedAt   time.Time `json:"created_at"`
}

func list[T, J any](in []T, f func(T) J) []J {
	out := make([]J, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

// OwnerJSON is a registered owner type.
type OwnerJSON struct {
	Type       string   `json:"type"`
	Label      string   `json:"label"`
	Categories []string `json:"categories"`
	Approval   bool     `json:"approval"`
}

func ownerJSON(o tasks.OwnerInfo) OwnerJSON {
	cs := o.Categories
	if cs == nil {
		cs = []string{}
	}
	return OwnerJSON{Type: o.Type, Label: o.Label, Categories: cs, Approval: o.Approval}
}

func (a *api) ownersList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	out, err := a.svc.OwnerTypes(r.Context(), actor)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"owners": list(out, ownerJSON)})
}

// --- items.

func (a *api) itemsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	q := r.URL.Query()
	f := taskssvc.Filter{OwnerType: q.Get("owner_type"), OwnerID: q.Get("owner_id"), OpenOnly: q.Get("open") == "1",
		AssigneeUserID: q.Get("assignee_user_id"), AssigneeVendorID: q.Get("assignee_vendor_id")}
	if s := q.Get("status"); s != "" {
		for _, st := range strings.Split(s, ",") {
			f.Statuses = append(f.Statuses, tasks.Status(st))
		}
	}
	if s := q.Get("due_before"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			bad(w)
			return
		}
		f.DueBefore = &t
	}
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			bad(w)
			return
		}
		f.Limit = n
	}
	out, err := a.svc.List(r.Context(), actor, f)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"items": list(out, itemJSON)})
}

func (a *api) itemOpen(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in struct {
		OwnerType     string     `json:"owner_type"`
		OwnerID       string     `json:"owner_id"`
		Category      string     `json:"category"`
		Title         string     `json:"title"`
		Details       string     `json:"details"`
		Priority      string     `json:"priority"`
		Emergency     bool       `json:"emergency"`
		DueAt         *time.Time `json:"due_at"`
		RequesterKind string     `json:"requester_kind"`
		RequesterID   string     `json:"requester_id"`
	}
	if !apihttp.DecodeJSON(w, r, &in, textBody) {
		bad(w)
		return
	}
	it, err := a.svc.Open(r.Context(), actor, taskssvc.OpenInput{OwnerType: in.OwnerType, OwnerID: in.OwnerID, Category: in.Category,
		Title: in.Title, Details: in.Details, Priority: tasks.Priority(in.Priority), Emergency: in.Emergency, DueAt: in.DueAt,
		Requester: tasks.Requester{Kind: tasks.RequesterKind(in.RequesterKind), ID: in.RequesterID}})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, itemJSON(it))
}

func (a *api) itemGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	it, err := a.svc.Get(r.Context(), actor, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, itemJSON(it))
}

func (a *api) itemMove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		To           string     `json:"to"`
		ScheduledFor *time.Time `json:"scheduled_for"`
		Priority     string     `json:"priority"`
		Details      *string    `json:"details"`
		DueAt        *time.Time `json:"due_at"`
		ClearDue     bool       `json:"clear_due"`
	}
	if !apihttp.DecodeJSON(w, r, &in, textBody) {
		bad(w)
		return
	}
	mv := taskssvc.Move{To: tasks.Status(in.To), Priority: tasks.Priority(in.Priority), Details: in.Details, DueAt: in.DueAt, ClearDue: in.ClearDue}
	if in.ScheduledFor != nil {
		mv.ScheduledFor = *in.ScheduledFor
	}
	it, err := a.svc.MoveItem(r.Context(), actor, id, mv)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, itemJSON(it))
}

type assigneeIn struct {
	UserID   string `json:"user_id"`
	VendorID string `json:"vendor_id"`
}

func (a *api) itemApprove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	a.assignLike(w, r, actor, a.svc.Approve)
}

func (a *api) itemAssign(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	a.assignLike(w, r, actor, a.svc.Assign)
}

func (a *api) assignLike(w http.ResponseWriter, r *http.Request, actor authz.Actor,
	do func(ctx context.Context, a authz.Actor, id string, who taskssvc.Assignee) (tasks.Item, error)) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in assigneeIn
	if !apihttp.DecodeJSON(w, r, &in, smallBody) {
		bad(w)
		return
	}
	it, err := do(r.Context(), actor, id, taskssvc.Assignee{UserID: in.UserID, VendorID: in.VendorID})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, itemJSON(it))
}

func (a *api) itemDecline(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if !apihttp.DecodeJSON(w, r, &in, smallBody) {
		bad(w)
		return
	}
	it, err := a.svc.Decline(r.Context(), actor, id, in.Reason)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, itemJSON(it))
}

func (a *api) commentsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	cs, err := a.svc.Comments(r.Context(), actor, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"comments": list(cs, commentJSON)})
}

func (a *api) commentAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Body   string `json:"body"`
		Shared bool   `json:"shared"`
	}
	if !apihttp.DecodeJSON(w, r, &in, textBody) {
		bad(w)
		return
	}
	c, err := a.svc.AddComment(r.Context(), actor, id, in.Body, in.Shared)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, commentJSON(c))
}

// --- vendors.

type vendorIn struct {
	Name     string `json:"name"`
	Trade    string `json:"trade"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Archived bool   `json:"archived"`
}

func (a *api) vendorsList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	vs, err := a.svc.Vendors(r.Context(), actor)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"vendors": list(vs, vendorJSON)})
}

func (a *api) vendorCreate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	var in vendorIn
	if !apihttp.DecodeJSON(w, r, &in, smallBody) || in.Archived {
		bad(w)
		return
	}
	v, err := a.svc.CreateVendor(r.Context(), actor, taskssvc.VendorInput{Name: in.Name, Trade: in.Trade, Phone: in.Phone, Email: in.Email})
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, vendorJSON(v))
}

func (a *api) vendorUpdate(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in vendorIn
	if !apihttp.DecodeJSON(w, r, &in, smallBody) {
		bad(w)
		return
	}
	v, err := a.svc.UpdateVendor(r.Context(), actor, id, taskssvc.VendorInput{Name: in.Name, Trade: in.Trade, Phone: in.Phone, Email: in.Email}, in.Archived)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, vendorJSON(v))
}

func (a *api) membersList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	ms, err := a.svc.VendorMembers(r.Context(), actor, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	if ms == nil {
		ms = []string{}
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"user_ids": ms})
}

func (a *api) memberAdd(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		UserID string `json:"user_id"`
	}
	if !apihttp.DecodeJSON(w, r, &in, smallBody) {
		bad(w)
		return
	}
	if err := a.svc.AddVendorMember(r.Context(), actor, id, in.UserID); err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

func (a *api) memberRemove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	if err := a.svc.RemoveVendorMember(r.Context(), actor, id); err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

// --- the assignee's own work.

func (a *api) mineList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	out, err := a.svc.MyWork(r.Context(), actor)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"items": list(out, assignedJSON)})
}

func (a *api) mineGet(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	v, err := a.svc.MyItem(r.Context(), actor, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, assignedJSON(v))
}

func (a *api) mineMove(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		To string `json:"to"`
	}
	if !apihttp.DecodeJSON(w, r, &in, smallBody) {
		bad(w)
		return
	}
	v, err := a.svc.MoveMine(r.Context(), actor, id, tasks.Status(in.To))
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, assignedJSON(v))
}

func assignedCommentJSON(c taskssvc.AssignedComment) AssignedCommentJSON {
	return AssignedCommentJSON{ID: c.ID, ByRequester: c.ByRequester, ByMe: c.ByMe, Body: c.Body, Shared: c.Shared, CreatedAt: c.CreatedAt}
}

func (a *api) mineComments(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	cs, err := a.svc.MyComments(r.Context(), actor, id)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"comments": list(cs, assignedCommentJSON)})
}

func (a *api) mineComment(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if !apihttp.DecodeJSON(w, r, &in, textBody) {
		bad(w)
		return
	}
	c, err := a.svc.CommentMine(r.Context(), actor, id, in.Body)
	if err != nil {
		apihttp.WriteServiceError(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, assignedCommentJSON(c))
}
