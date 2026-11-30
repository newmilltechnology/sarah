package propsvc

import (
	"context"
	"errors"
	"sort"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// Lease end (Nicky's scope v2): a lease that ends owing money goes to the
// Arrears list, where it stays until it is paid or the administrator writes
// it off. Once every lease of a resident has ended, nothing is owed and the
// business's keep-for-N-days has passed, the erase job overwrites the
// resident's name and contact details, erases their documents and the
// photos and videos of their repair requests, and blanks what they wrote on
// those requests. The rows stay, so the unit's history and the ledger keep
// their links, with no name.

// Audit actions for lease end.
const (
	ActionArrearsRead   = "property.arrears_read"
	ActionWriteOff      = "property.lease_write_off"
	ActionResidentErase = "property.resident.erase"
)

// EraseJobName is the erase job's name; its changes are audited as
// "system:" + this name.
const EraseJobName = "property_erase"

// ArrearsEntry is one ended lease that still owes.
type ArrearsEntry struct {
	Lease   property.Lease
	Balance payments.Money // what is owed, above zero
}

// Arrears lists the ended leases that still owe, oldest ending first.
// Admin only; the read is audited.
func (s *Service) Arrears(ctx context.Context, a authz.Actor) ([]ArrearsEntry, error) {
	st := step{action: ActionArrearsRead, objType: ObjectLease, class: phiguard.P1, act: authz.ActionRead, adminOnly: true, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	leases, err := s.store.ListLeases(ctx, a.TenantID, "")
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeError)
		return nil, ErrInternal
	}
	out := []ArrearsEntry{}
	for _, l := range leases {
		if l.Status != property.Ended {
			continue
		}
		bal, err := s.balance(ctx, a.TenantID, l.ID)
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeError)
			return nil, ErrInternal
		}
		if bal.Cents > 0 {
			out = append(out, ArrearsEntry{Lease: l, Balance: bal})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Lease.EndedOn.Before(*out[j].Lease.EndedOn) })
	return out, s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeAllowed)
}

func (s *Service) balance(ctx context.Context, tenantID, leaseID string) (payments.Money, error) {
	cs, ps, err := s.store.Ledger(ctx, tenantID, leaseID)
	if err != nil {
		return payments.Money{}, err
	}
	return property.Balance(cs, ps)
}

// WriteOff clears what an ended lease still owes with one adjustment of
// minus the balance, dated on, which takes it off the Arrears list. Admin
// only.
func (s *Service) WriteOff(ctx context.Context, a authz.Actor, leaseID string, on time.Time) (property.Charge, error) {
	l, err := load(ctx, s, a, ObjectLease, leaseID, func() (property.Lease, error) { return s.store.GetLease(ctx, a.TenantID, leaseID) })
	if err != nil {
		return property.Charge{}, err
	}
	id, err := newID()
	if err != nil {
		return property.Charge{}, err
	}
	st := step{action: ActionWriteOff, objType: ObjectLease, objID: leaseID, class: phiguard.P1, act: authz.ActionWrite, adminOnly: true, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Charge{}, err
	}
	bal, err := s.balance(ctx, a.TenantID, leaseID)
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, leaseID, OutcomeError)
		return property.Charge{}, ErrInternal
	}
	on = time.Date(on.Year(), on.Month(), on.Day(), 0, 0, 0, 0, time.UTC)
	c := property.Charge{ID: id, TenantID: a.TenantID, LeaseID: leaseID, Kind: property.Adjustment,
		Amount: payments.Money{Cents: -bal.Cents, Currency: bal.Currency}, DueOn: on, Synthetic: true, CreatedAt: s.now()}
	if l.Status != property.Ended || bal.Cents <= 0 || c.Validate() != nil {
		return property.Charge{}, s.deny(ctx, a, st)
	}
	return c, s.commit(ctx, a, st, func() error { return s.store.InsertCharge(ctx, c, a.UserID) })
}

// FileEraser removes an upload's bytes for good: the core's
// uploads.Service.Erase.
type FileEraser interface {
	Erase(ctx context.Context, job authz.SystemJob, tenantID, id string) error
}

// Erasure is everything one resident's erasure changes, saved at once.
type Erasure struct {
	Resident    property.Resident // already overwritten with the tombstone
	DocumentIDs []string          // documents whose bytes and titles go
	MediaIDs    []string          // media rows whose files were erased
	RequestIDs  []string          // requests whose details the resident wrote
	At          time.Time
}

// EraseRun says what one run of the erase job did.
type EraseRun struct {
	Residents int
	Files     int
}

// EraseDue is the erase job for one business on the calendar date today.
// It erases every resident who is due: at least one lease, every lease
// ended, nothing owed on any, and the last one ended at least the
// keep-for-N-days setting ago. A resident whose files cannot all be erased
// is left for the next run. Nothing happens while the module is off.
func (s *Service) EraseDue(ctx context.Context, job authz.SystemJob, tenantID string, today time.Time, files FileEraser) (EraseRun, error) {
	var run EraseRun
	if job.Check() != nil || !ids.IsUUID(tenantID) || files == nil {
		return run, ErrInvalid
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	cfg, err := s.config.Config(ctx, tenantID)
	if err != nil {
		return run, ErrInternal
	}
	if !cfg.Enabled {
		return run, nil
	}
	leases, err := s.store.ListLeases(ctx, tenantID, "")
	if err != nil {
		return run, ErrInternal
	}
	residents, err := s.store.ListResidents(ctx, tenantID)
	if err != nil {
		return run, ErrInternal
	}
	owes := map[string]bool{}
	for _, l := range leases {
		if l.Status != property.Ended {
			continue
		}
		bal, err := s.balance(ctx, tenantID, l.ID)
		if err != nil {
			return run, ErrInternal
		}
		open, err := s.depositOpen(ctx, tenantID, l.ID)
		if err != nil {
			return run, ErrInternal
		}
		owes[l.ID] = bal.Cents > 0 || open // a deposit statement still owed holds erasure too
	}
	byResident := map[string][]property.Lease{}
	for _, l := range leases {
		for _, id := range l.ResidentIDs {
			byResident[id] = append(byResident[id], l)
		}
	}
	erased := map[string]bool{}
	due := []property.Resident{}
	for _, r := range residents {
		if r.ErasedAt != nil {
			erased[r.ID] = true
			continue
		}
		if dueForErase(byResident[r.ID], owes, today, cfg.KeepDays) {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return run, nil
	}
	for _, r := range due {
		erased[r.ID] = true // counted for shared leases below
	}
	requests, err := s.store.ListRequests(ctx, tenantID, false)
	if err != nil {
		return run, ErrInternal
	}
	leaseDocsDone := map[string]bool{}
	var firstErr error
	for _, r := range due {
		n, err := s.eraseOne(ctx, job, tenantID, r, byResident[r.ID], erased, leaseDocsDone, requests, files)
		run.Files += n
		if err != nil {
			erased[r.ID] = false
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		run.Residents++
	}
	return run, firstErr
}

// dueForErase reports whether a resident with these leases is due.
func dueForErase(leases []property.Lease, owes map[string]bool, today time.Time, keepDays int) bool {
	if len(leases) == 0 {
		return false
	}
	var last time.Time
	for _, l := range leases {
		if l.Status != property.Ended || l.EndedOn == nil || owes[l.ID] {
			return false
		}
		if l.EndedOn.After(last) {
			last = *l.EndedOn
		}
	}
	return !today.Before(last.AddDate(0, 0, keepDays))
}

func (s *Service) eraseOne(ctx context.Context, job authz.SystemJob, tenantID string, r property.Resident, leases []property.Lease,
	erased, leaseDocsDone map[string]bool, requests []property.Request, files FileEraser) (int, error) {
	now := s.now()
	e := Erasure{Resident: r.Erase(now), At: now}
	if e.Resident.Validate() != nil {
		return 0, ErrInternal
	}
	n := 0
	addDocs := func(owner property.OwnerType, id string) error {
		docs, err := s.store.ListDocuments(ctx, tenantID, owner, id)
		if err != nil {
			return err
		}
		for _, d := range docs {
			if d.ErasedAt != nil {
				continue
			}
			if d.UploadID != "" {
				// The file first, as for media below.
				if err := files.Erase(ctx, job, tenantID, d.UploadID); err != nil {
					_ = s.recordJob(ctx, job, tenantID, ActionResidentErase, ObjectResident, r.ID, OutcomeError)
					return err
				}
				n++
			}
			e.DocumentIDs = append(e.DocumentIDs, d.ID)
		}
		return nil
	}
	if err := addDocs(property.OwnerResident, r.ID); err != nil {
		return n, ErrInternal
	}
	// A lease's documents go with its last resident still named.
	var leaseDocs []string
	for _, l := range leases {
		all := true
		for _, id := range l.ResidentIDs {
			all = all && erased[id]
		}
		if all && !leaseDocsDone[l.ID] {
			if err := addDocs(property.OwnerLease, l.ID); err != nil {
				return n, ErrInternal
			}
			leaseDocs = append(leaseDocs, l.ID)
		}
	}
	for _, q := range requests {
		if q.ResidentID != r.ID {
			continue
		}
		if q.Details != "" {
			e.RequestIDs = append(e.RequestIDs, q.ID)
		}
		media, err := s.store.ListMedia(ctx, tenantID, q.ID)
		if err != nil {
			return n, ErrInternal
		}
		for _, m := range media {
			if !m.Attached() || m.ErasedAt != nil {
				continue
			}
			// The file first: a failure leaves the rows for the next run,
			// and erasing an erased file again does nothing.
			if err := files.Erase(ctx, job, tenantID, m.UploadID); err != nil {
				_ = s.recordJob(ctx, job, tenantID, ActionResidentErase, ObjectResident, r.ID, OutcomeError)
				return n, ErrInternal
			}
			n++
			e.MediaIDs = append(e.MediaIDs, m.ID)
		}
	}
	if err := s.recordJob(ctx, job, tenantID, ActionResidentErase, ObjectResident, r.ID, OutcomeAllowed); err != nil {
		return n, err
	}
	// The customer record first: a failure leaves the property's row
	// unerased, so the next run tries both again; erasing an erased
	// record again is no error.
	if s.people != nil {
		if err := s.people.Erase(ctx, tenantID, r.ID); err != nil {
			_ = s.recordJob(ctx, job, tenantID, ActionResidentErase, ObjectResident, r.ID, OutcomeError)
			return n, ErrInternal
		}
	}
	if err := s.store.EraseResident(ctx, tenantID, e); err != nil {
		_ = s.recordJob(ctx, job, tenantID, ActionResidentErase, ObjectResident, r.ID, OutcomeError)
		if errors.Is(err, ErrConflict) {
			return n, nil // erased meanwhile
		}
		return n, ErrInternal
	}
	for _, id := range leaseDocs {
		leaseDocsDone[id] = true
	}
	return n, nil
}
