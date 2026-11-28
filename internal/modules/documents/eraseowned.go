package documents

import (
	"context"
	"strconv"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/uploads"
)

// ActionEraseOwned is the audit action of one EraseOwned call; its object
// is the owner, and its object id carries the count: "<owner id>#<n>".
const ActionEraseOwned = "documents.erase_owned"

// recordJob writes an audit row for a system job: no actor user, the
// job's source.
func (s *Service) recordJob(ctx context.Context, job authz.SystemJob, tenantID, action, objType, objID, outcome string) error {
	if !ids.IsUUID(tenantID) {
		return ErrInternal
	}
	if err := s.writer.Record(ctx, audit.Event{TenantID: tenantID, Action: action, ObjectType: objType, ObjectID: objID,
		Outcome: outcome, Source: job.Source()}); err != nil {
		return ErrInternal
	}
	return nil
}

// eraseUploads erases every upload under a document's ref through the
// core, in flight or complete, and marks the document's files erased.
func (s *Service) eraseUploads(ctx context.Context, files *uploads.Service, tenantID, id string) error {
	if _, err := files.EraseRef(ctx, authz.SystemJob{Name: JobName}, tenantID, Name, UploadKind, id); err != nil {
		return err
	}
	return s.store.MarkFileErased(ctx, tenantID, id, s.now())
}

func (s *Service) refuseJob(ctx context.Context, job authz.SystemJob, tenantID, objType, objID, outcome string, err error) error {
	_ = s.recordJob(ctx, job, tenantID, ActionEraseOwned, objType, objID, outcome)
	return err
}

// EraseOwned erases every document of one owner, pending and ready, for
// the system job of the module that registered the owner type (a customer
// being erased, say), and returns how many it erased now. Each document is
// audited "documents.erase" naming the job, then marked erased (never
// deleted); then, for every erased document of the owner not yet marked,
// every upload under its ref (in flight or complete) is erased through the
// core as the documents job (uploads.Service.EraseRef), and the document
// marked. An upload in flight then fails at Finish, its bytes removed. The
// call is audited "documents.erase_owned" with the count.
//
// It does not ask the owner whether the record exists: the owner may be
// part way through its own erasure. It is safe to run again: a document
// already erased is not counted, and a file whose erasure failed is tried
// again. With no upload path, it succeeds only when no file needs erasing.
func (s *Service) EraseOwned(ctx context.Context, job authz.SystemJob, tenantID, ownerType, ownerID string) (int, error) {
	if job.Check() != nil || !ids.IsUUID(tenantID) {
		return 0, s.refuseJob(ctx, job, tenantID, ObjectDocument, "", OutcomeDenied, ErrForbidden)
	}
	o, ok := s.owners.Owner(ownerType)
	if !ok || !ValidOwnerID(ownerID) {
		return 0, s.refuseJob(ctx, job, tenantID, ObjectDocument, "", OutcomeDenied, ErrNotFoundClient)
	}
	if job.Name != o.Module {
		return 0, s.refuseJob(ctx, job, tenantID, ownerType, ownerID, OutcomeDenied, ErrForbidden)
	}
	docs, err := s.store.List(ctx, tenantID, ownerType, ownerID)
	if err != nil {
		return 0, s.refuseJob(ctx, job, tenantID, ownerType, ownerID, OutcomeError, ErrInternal)
	}
	files := s.files.Load()
	if files == nil {
		for _, d := range docs {
			if d.UploadID != "" && d.FileErasedAt == nil {
				return 0, s.refuseJob(ctx, job, tenantID, ownerType, ownerID, OutcomeError, ErrInternal)
			}
		}
	}
	n := 0
	for _, d := range docs {
		if d.ErasedAt != nil {
			continue
		}
		if err := s.recordJob(ctx, job, tenantID, ActionErase, ObjectDocument, d.ID, OutcomeAllowed); err != nil {
			return n, err
		}
		erased, err := s.store.EraseByJob(ctx, tenantID, d.ID, job.Name, s.now())
		if err != nil {
			_ = s.recordJob(ctx, job, tenantID, ActionErase, ObjectDocument, d.ID, OutcomeError)
			return n, ErrInternal
		}
		if erased {
			n++
		}
	}
	// Read the rows again: an upload may have attached between the list and
	// the erasure, and its file must go too.
	docs, err = s.store.List(ctx, tenantID, ownerType, ownerID)
	if err != nil {
		return n, s.refuseJob(ctx, job, tenantID, ownerType, ownerID+"#"+strconv.Itoa(n), OutcomeError, ErrInternal)
	}
	for _, d := range docs {
		if d.ErasedAt == nil || d.FileErasedAt != nil {
			continue
		}
		if files == nil {
			if d.UploadID != "" {
				return n, s.refuseJob(ctx, job, tenantID, ownerType, ownerID+"#"+strconv.Itoa(n), OutcomeError, ErrInternal)
			}
			continue // no upload path: no upload can exist; a later run with one sweeps the ref
		}
		if err := s.eraseUploads(ctx, files, tenantID, d.ID); err != nil {
			_ = s.recordJob(ctx, job, tenantID, ActionErase, ObjectDocument, d.ID, OutcomeError)
			return n, s.refuseJob(ctx, job, tenantID, ownerType, ownerID+"#"+strconv.Itoa(n), OutcomeError, ErrInternal)
		}
	}
	if err := s.recordJob(ctx, job, tenantID, ActionEraseOwned, ownerType, ownerID+"#"+strconv.Itoa(n), OutcomeAllowed); err != nil {
		return n, err
	}
	return n, nil
}
