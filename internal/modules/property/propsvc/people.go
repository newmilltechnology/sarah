package propsvc

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
)

// People is where a resident's personal data lives once the property
// layer sits on the customers base (plan v2, property step 6): a resident
// is a customer record, and the property module keeps only its own index
// of which customers are residents (the store's resident rows, with no
// personal field). The build's wiring gives the service a People over the
// customers module; without one (the memory store in tests) the store's
// rows carry every field, as before.
type People interface {
	// Add makes the resident's customer record, as the actor, and returns
	// its id, which becomes the resident's.
	Add(ctx context.Context, a authz.Actor, r property.Resident) (string, error)
	// Change saves the resident's names, addresses and consents, as the
	// actor.
	Change(ctx context.Context, a authz.Actor, r property.Resident) error
	// Read fills r's personal fields from its customer record, as the actor
	// (the office's reads).
	Read(ctx context.Context, a authz.Actor, r *property.Resident) error
	// ReadForJob fills r's names, and its email and phone where the
	// customer agreed to that channel, for the module's own jobs and the
	// resident's own pages.
	ReadForJob(ctx context.Context, tenantID string, r *property.Resident) error
	// Erase erases the resident's customer record.
	Erase(ctx context.Context, tenantID, id string) error
}

// SetPeople gives the service the build's People. Call it before the
// service is used.
func (s *Service) SetPeople(p People) { s.people = p }

// residentForJob is one resident with its personal fields, for the
// module's jobs and the resident portal.
func (s *Service) residentForJob(ctx context.Context, tenantID, id string) (property.Resident, error) {
	r, err := s.store.GetResident(ctx, tenantID, id)
	if err != nil || s.people == nil || r.ErasedAt != nil {
		return tombstone(r), err
	}
	// A customer record gone or unreadable: the resident is reached on no
	// channel, and named by no one.
	_ = s.people.ReadForJob(ctx, tenantID, &r)
	return r, nil
}

// residentFor is one resident with its personal fields, read as the
// actor.
func (s *Service) residentFor(ctx context.Context, a authz.Actor, id string) (property.Resident, error) {
	r, err := s.store.GetResident(ctx, a.TenantID, id)
	if err != nil || s.people == nil || r.ErasedAt != nil {
		return tombstone(r), err
	}
	if err := s.people.Read(ctx, a, &r); err != nil {
		return property.Resident{}, ErrNotFound
	}
	return r, nil
}

// tombstone gives an erased resident the tombstone names: its customer
// record holds no names any more.
func tombstone(r property.Resident) property.Resident {
	if r.ErasedAt != nil {
		r.FirstName, r.LastName = property.ErasedFirstName, property.ErasedLastName
	}
	return r
}

// residentsForJob is every resident with its personal fields, for the
// module's jobs and the resident portal.
func (s *Service) residentsForJob(ctx context.Context, tenantID string) ([]property.Resident, error) {
	rs, err := s.store.ListResidents(ctx, tenantID)
	if err != nil || s.people == nil {
		return rs, err
	}
	for i := range rs {
		if rs[i].ErasedAt == nil {
			_ = s.people.ReadForJob(ctx, tenantID, &rs[i]) // unreadable: reached on no channel
		}
	}
	return rs, nil
}
