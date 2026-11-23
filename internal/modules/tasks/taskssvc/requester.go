package taskssvc

import (
	"context"
	"errors"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/tasks"
)

// Calls a layer's portal makes for a requester, such as a resident asking
// for a repair. No route reaches them: the calling module has already
// signed the person in and checked they may ask about that record (property
// checks the unit is on one of their active leases). Each is audited with
// no actor user and the source "tasks:requester".

// RequesterRef is a signed-in requester of one business.
type RequesterRef struct {
	TenantID  string
	Requester tasks.Requester
}

func (r RequesterRef) valid() bool { return ids.IsUUID(r.TenantID) && r.Requester.Valid() }

// RequesterOpen is what a requester sends.
type RequesterOpen struct {
	OwnerType string
	OwnerID   string
	Category  string
	Title     string
	Details   string
	// Emergency skips approval and makes the item urgent.
	Emergency bool
}

func (s *Service) recordRequester(ctx context.Context, ref RequesterRef, action, objType, objID, outcome string) error {
	return s.recordAs(ctx, ref.TenantID, "", requesterSource, action, objType, objID, outcome)
}

// OpenFor opens an item for a requester. It waits for approval when the
// owner type asks for it, unless it is an emergency, which starts open and
// urgent.
func (s *Service) OpenFor(ctx context.Context, ref RequesterRef, in RequesterOpen) (tasks.Item, error) {
	id, err := newID()
	if err != nil {
		return tasks.Item{}, err
	}
	o, ok := s.owners.Owner(in.OwnerType)
	if !ref.valid() || !ok || !tasks.ValidOwnerID(in.OwnerID) || o.Exists(ctx, ref.TenantID, in.OwnerID) != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterOpen, ObjectItem, id, OutcomeDenied)
		return tasks.Item{}, ErrInvalid
	}
	now := s.now()
	it := tasks.Item{ID: id, TenantID: ref.TenantID, OwnerType: in.OwnerType, OwnerID: in.OwnerID, Category: in.Category,
		Title: in.Title, Details: in.Details, Priority: tasks.Normal, Status: tasks.Open, Requester: ref.Requester,
		Synthetic: true, CreatedAt: now, UpdatedAt: now}
	if in.Emergency {
		it.Emergency, it.Priority = true, tasks.Urgent
	} else if o.Approval {
		it.Status = tasks.Pending
	}
	if !o.HasCategory(it.Category) || it.Validate() != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterOpen, ObjectItem, id, OutcomeDenied)
		return tasks.Item{}, ErrInvalid
	}
	if err := s.recordRequester(ctx, ref, ActionRequesterOpen, ObjectItem, id, OutcomeAllowed); err != nil {
		return tasks.Item{}, err
	}
	if err := s.store.InsertItem(ctx, it); err != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterOpen, ObjectItem, id, OutcomeError)
		return tasks.Item{}, ErrInternal
	}
	return it, nil
}

// ListFor returns the items the requester asked for, newest first; of one
// owner type when ownerType is set. The read is audited.
func (s *Service) ListFor(ctx context.Context, ref RequesterRef, ownerType string) ([]tasks.Item, error) {
	if !ref.valid() || ownerType != "" && !tasks.ValidOwnerType(ownerType) {
		_ = s.recordRequester(ctx, ref, ActionRequesterRead, ObjectItem, "", OutcomeDenied)
		return nil, ErrInvalid
	}
	items, err := s.store.ListItems(ctx, ref.TenantID, Filter{OwnerType: ownerType, Requester: ref.Requester})
	if err != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterRead, ObjectItem, "", OutcomeError)
		return nil, ErrInternal
	}
	out := make([]tasks.Item, 0, len(items))
	for _, it := range items {
		if it.Requester == ref.Requester {
			out = append(out, requesterView(it))
		}
	}
	return out, s.recordRequester(ctx, ref, ActionRequesterRead, ObjectItem, "", OutcomeAllowed)
}

// requesterView leaves out who is assigned: the requester sees the status,
// times and decline reason, not staff or vendor ids.
func requesterView(it tasks.Item) tasks.Item {
	it.AssigneeUserID, it.AssigneeVendorID, it.CreatedBy = "", "", ""
	return it
}

// itemFor loads an item the requester asked for; anything else is not
// found, audited.
func (s *Service) itemFor(ctx context.Context, ref RequesterRef, action, id string) (tasks.Item, error) {
	if !ref.valid() || !ids.IsUUID(id) {
		_ = s.recordRequester(ctx, ref, action, ObjectItem, "", OutcomeDenied)
		return tasks.Item{}, ErrNotFoundClient
	}
	it, err := s.store.GetItem(ctx, ref.TenantID, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		_ = s.recordRequester(ctx, ref, action, ObjectItem, id, OutcomeError)
		return tasks.Item{}, ErrInternal
	}
	if err != nil || it.Requester != ref.Requester {
		_ = s.recordRequester(ctx, ref, action, ObjectItem, id, OutcomeDenied)
		return tasks.Item{}, ErrNotFoundClient
	}
	return it, nil
}

// ItemFor returns one item the requester asked for. The read is audited.
func (s *Service) ItemFor(ctx context.Context, ref RequesterRef, id string) (tasks.Item, error) {
	it, err := s.itemFor(ctx, ref, ActionRequesterRead, id)
	if err != nil {
		return tasks.Item{}, err
	}
	return requesterView(it), s.recordRequester(ctx, ref, ActionRequesterRead, ObjectItem, id, OutcomeAllowed)
}

// RequesterComment is a shared comment as the requester sees it: theirs,
// or from the business, never naming who on staff wrote it.
type RequesterComment struct {
	ID        string
	ByMe      bool
	Body      string
	CreatedAt time.Time
}

// SharedComments returns the shared comments on the requester's item,
// oldest first. The read is audited.
func (s *Service) SharedComments(ctx context.Context, ref RequesterRef, id string) ([]RequesterComment, error) {
	if _, err := s.itemFor(ctx, ref, ActionRequesterRead, id); err != nil {
		return nil, err
	}
	cs, err := s.store.ListComments(ctx, ref.TenantID, id, true)
	if err != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterRead, ObjectComment, id, OutcomeError)
		return nil, ErrInternal
	}
	out := make([]RequesterComment, 0, len(cs))
	for _, c := range cs {
		if c.Shared {
			out = append(out, RequesterComment{ID: c.ID, ByMe: c.AuthorRequester == ref.Requester, Body: c.Body, CreatedAt: c.CreatedAt})
		}
	}
	return out, s.recordRequester(ctx, ref, ActionRequesterRead, ObjectComment, id, OutcomeAllowed)
}

// CommentFor adds the requester's comment to their own item that is not
// final. It is always shared.
func (s *Service) CommentFor(ctx context.Context, ref RequesterRef, id, body string) (tasks.Comment, error) {
	it, err := s.itemFor(ctx, ref, ActionRequesterNote, id)
	if err != nil {
		return tasks.Comment{}, err
	}
	cid, err := newID()
	if err != nil {
		return tasks.Comment{}, err
	}
	c := tasks.Comment{ID: cid, TenantID: ref.TenantID, ItemID: id, AuthorRequester: ref.Requester, Body: body,
		Shared: true, Synthetic: true, CreatedAt: s.now()}
	if it.Status.Final() || c.Validate() != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterNote, ObjectComment, id, OutcomeDenied)
		return tasks.Comment{}, ErrInvalid
	}
	if err := s.recordRequester(ctx, ref, ActionRequesterNote, ObjectComment, cid, OutcomeAllowed); err != nil {
		return tasks.Comment{}, err
	}
	if err := s.store.InsertComment(ctx, c); err != nil {
		_ = s.recordRequester(ctx, ref, ActionRequesterNote, ObjectComment, cid, OutcomeError)
		return tasks.Comment{}, ErrInternal
	}
	return c, nil
}

// EraseRequester is for an erase job: it removes r from every item that
// names them and erases the comments they wrote, keeping who wrote what
// only as "the requester" and when. The job is audited under its own
// source.
func (s *Service) EraseRequester(ctx context.Context, job authz.SystemJob, tenantID string, r tasks.Requester) error {
	if job.Check() != nil || !ids.IsUUID(tenantID) || !r.Valid() {
		return ErrInvalid
	}
	if _, _, err := s.store.EraseRequester(ctx, tenantID, r, s.now()); err != nil {
		_ = s.recordAs(ctx, tenantID, "", job.Source(), ActionRequesterErase, ObjectItem, "", OutcomeError)
		return ErrInternal
	}
	return s.recordAs(ctx, tenantID, "", job.Source(), ActionRequesterErase, ObjectItem, "", OutcomeAllowed)
}
