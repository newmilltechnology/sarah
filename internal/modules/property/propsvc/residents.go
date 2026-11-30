package propsvc

import (
	"context"
	"sort"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/phiguard"
)

// ResidentInput is what the office enters for a resident.
type ResidentInput struct {
	FirstName, LastName, Email, Phone string
	EmailOK, SMSOK                    bool
	Archived                          bool // updates only
}

// CreateResident adds a resident. P1: admin and front desk. With the
// build's People, the resident is a customer record first (its id is the
// resident's), and the store keeps the property's own row.
func (s *Service) CreateResident(ctx context.Context, a authz.Actor, in ResidentInput) (property.Resident, error) {
	id, err := newID()
	if err != nil {
		return property.Resident{}, err
	}
	st := step{action: ActionResidentCreate, objType: ObjectResident, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Resident{}, err
	}
	r := property.Resident{ID: id, TenantID: a.TenantID, FirstName: in.FirstName, LastName: in.LastName, Email: in.Email,
		Phone: in.Phone, EmailOK: in.EmailOK, SMSOK: in.SMSOK, Synthetic: true, CreatedAt: s.now()}
	if r.Validate() != nil {
		return property.Resident{}, s.deny(ctx, a, st)
	}
	if s.people != nil {
		cid, err := s.people.Add(ctx, a, r)
		if err != nil {
			_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, st.objID, OutcomeError)
			return property.Resident{}, ErrInternal
		}
		r.ID, st.objID = cid, cid
	}
	return r, s.commit(ctx, a, st, func() error { return s.store.InsertResident(ctx, r, a.UserID) })
}

// UpdateResident changes a resident's names, addresses, consents or
// archived.
func (s *Service) UpdateResident(ctx context.Context, a authz.Actor, id string, in ResidentInput) (property.Resident, error) {
	r, err := load(ctx, s, a, ObjectResident, id, func() (property.Resident, error) { return s.residentFor(ctx, a, id) })
	if err != nil {
		return property.Resident{}, err
	}
	st := step{action: ActionResidentUpdate, objType: ObjectResident, objID: id, class: phiguard.P1, act: authz.ActionWrite, needsOn: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Resident{}, err
	}
	r.FirstName, r.LastName, r.Email, r.Phone, r.EmailOK, r.SMSOK, r.Archived =
		in.FirstName, in.LastName, in.Email, in.Phone, in.EmailOK, in.SMSOK, in.Archived
	if r.Validate() != nil {
		return property.Resident{}, s.deny(ctx, a, st)
	}
	return r, s.commit(ctx, a, st, func() error {
		if s.people != nil && r.ErasedAt == nil {
			if err := s.people.Change(ctx, a, r); err != nil {
				return ErrInternal
			}
		}
		return s.store.UpdateResident(ctx, r)
	})
}

// GetResident returns one resident. The read is audited.
func (s *Service) GetResident(ctx context.Context, a authz.Actor, id string) (property.Resident, error) {
	r, err := load(ctx, s, a, ObjectResident, id, func() (property.Resident, error) { return s.residentFor(ctx, a, id) })
	if err != nil {
		return property.Resident{}, err
	}
	st := step{action: ActionResidentRead, objType: ObjectResident, objID: id, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return property.Resident{}, err
	}
	if err := s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, id, OutcomeAllowed); err != nil {
		return property.Resident{}, err
	}
	return r, nil
}

// ListResidents returns every resident, by last then first name. The read
// is audited.
func (s *Service) ListResidents(ctx context.Context, a authz.Actor) ([]property.Resident, error) {
	st := step{action: ActionResidentRead, objType: ObjectResident, class: phiguard.P1, act: authz.ActionRead, hidden: true}
	if err := s.allow(ctx, a, st); err != nil {
		return nil, err
	}
	out, err := s.store.ListResidents(ctx, a.TenantID)
	if err == nil && s.people != nil {
		for i := range out {
			if out[i].ErasedAt != nil {
				out[i] = tombstone(out[i])
				continue
			}
			if err = s.people.Read(ctx, a, &out[i]); err != nil {
				break
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].LastName != out[j].LastName {
				return out[i].LastName < out[j].LastName
			}
			return out[i].FirstName < out[j].FirstName
		})
	}
	if err != nil {
		_ = s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeError)
		return nil, ErrInternal
	}
	if err := s.record(ctx, a.TenantID, a.UserID, st.action, st.objType, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}
