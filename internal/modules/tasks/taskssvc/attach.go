package taskssvc

import (
	"context"
	"errors"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// The checks the documents module runs when files attach to a work item
// (owner type "tasks.item"). Documents audits the file access itself; these
// say only whether the item is live and whether the actor may read or
// change it, by the same rules as the item: the core decision, then the
// item's own owner rule. A refusal is audited here like any other.

// Audit actions for the attachment checks.
const (
	ActionAttachRead  = "tasks.attachment_read"
	ActionAttachWrite = "tasks.attachment_write"
)

// ItemExists reports whether id is a work item of the tenant whose owner
// type this build registers. Any other answer is ErrNotFoundClient.
func (s *Service) ItemExists(ctx context.Context, tenantID, id string) error {
	if !ids.IsUUID(id) || !ids.IsUUID(tenantID) {
		return ErrNotFoundClient
	}
	it, err := s.store.GetItem(ctx, tenantID, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFoundClient
	}
	if err != nil {
		return ErrInternal
	}
	if _, ok := s.owners.Owner(it.OwnerType); !ok {
		return ErrNotFoundClient
	}
	return nil
}

// MayReadItem is nil when a may read work item id and so its files.
func (s *Service) MayReadItem(ctx context.Context, a authz.Actor, id string) error {
	_, _, _, err := s.loadItem(ctx, a, ActionAttachRead, id, authz.ActionRead)
	return err
}

// MayWriteItem is nil when a may change work item id and so attach files.
func (s *Service) MayWriteItem(ctx context.Context, a authz.Actor, id string) error {
	_, _, _, err := s.loadItem(ctx, a, ActionAttachWrite, id, authz.ActionWrite)
	return err
}
