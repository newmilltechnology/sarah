package propsvc

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/property"
)

// fakePeople stands in for the customers module: it keeps each resident's
// personal fields by id.
type fakePeople struct {
	recs    map[string]property.Resident
	changed int
	erased  []string
}

func (f *fakePeople) Add(ctx context.Context, a authz.Actor, r property.Resident) (string, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return "", err
	}
	f.recs[id] = r
	return id, nil
}

func (f *fakePeople) Change(ctx context.Context, a authz.Actor, r property.Resident) error {
	f.changed++
	f.recs[r.ID] = r
	return nil
}

func (f *fakePeople) Read(ctx context.Context, a authz.Actor, r *property.Resident) error {
	p, ok := f.recs[r.ID]
	if !ok {
		return errors.New("SYNTH not found")
	}
	r.FirstName, r.LastName, r.Email, r.Phone, r.EmailOK, r.SMSOK = p.FirstName, p.LastName, p.Email, p.Phone, p.EmailOK, p.SMSOK
	return nil
}

func (f *fakePeople) ReadForJob(ctx context.Context, tenantID string, r *property.Resident) error {
	p, ok := f.recs[r.ID]
	if !ok {
		return errors.New("SYNTH not found")
	}
	r.FirstName, r.LastName = p.FirstName, p.LastName
	if p.EmailOK {
		r.Email, r.EmailOK = p.Email, true
	}
	return nil
}

func (f *fakePeople) Erase(ctx context.Context, tenantID, id string) error {
	f.erased = append(f.erased, id)
	delete(f.recs, id)
	return nil
}

// With People, a resident is the customer record People made: its id is
// the record's, the office's reads and changes go through People, and a
// job reads only what the resident agreed to.
func TestResidentsThroughPeople(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	ppl := &fakePeople{recs: map[string]property.Resident{}}
	f.svc.SetPeople(ppl)

	r, err := f.svc.CreateResident(ctx, desk, ResidentInput{FirstName: "SYNTH Ada", LastName: "Example", Email: "synth-ada@example.com", EmailOK: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ppl.recs[r.ID]; !ok {
		t.Fatal("the resident's id is not the customer record's")
	}
	// The record, not the property's row, gives the names.
	ppl.recs[r.ID] = property.Resident{FirstName: "SYNTH Record", LastName: "Name", Email: "synth-ada@example.com", EmailOK: true}
	got, err := f.svc.GetResident(ctx, desk, r.ID)
	if err != nil || got.FirstName != "SYNTH Record" {
		t.Fatalf("GetResident = %+v, %v", got, err)
	}
	if _, err := f.svc.UpdateResident(ctx, desk, r.ID, ResidentInput{FirstName: "SYNTH Ada", LastName: "Changed"}); err != nil || ppl.changed != 1 {
		t.Fatalf("UpdateResident: %v, %d changes", err, ppl.changed)
	}
	list, err := f.svc.ListResidents(ctx, desk)
	if err != nil || len(list) != 1 || list[0].LastName != "Changed" {
		t.Fatalf("ListResidents = %+v, %v", list, err)
	}
	job, err := f.svc.residentForJob(ctx, synthTenant, r.ID)
	if err != nil || job.Email != "" || job.EmailOK {
		t.Fatalf("a job read an address the resident did not agree to: %+v %v", job, err)
	}
	// A record gone: the job reaches the resident on no channel.
	delete(ppl.recs, r.ID)
	if job, err := f.svc.residentForJob(ctx, synthTenant, r.ID); err != nil || job.EmailOK || job.SMSOK {
		t.Fatalf("a resident with no record = %+v, %v", job, err)
	}
}
