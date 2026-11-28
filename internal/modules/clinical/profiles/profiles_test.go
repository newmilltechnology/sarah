package profiles

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/phiguard"
)

const (
	tenant   = "6a6a6a6a-0000-4000-8000-000000000001"
	customer = "6a6a6a6a-0000-4000-8000-0000000000d1"
	clin     = "6a6a6a6a-0000-4000-8000-0000000000c1"
	desk     = "6a6a6a6a-0000-4000-8000-0000000000f1"
)

type visible struct{}

func (visible) Exists(context.Context, string, authz.Actor, string) error { return nil }

// allowed is intake read and write for the clinician, nothing for the desk.
func allowed(a authz.Actor, _, _ string, g custperm.Group, _ custperm.Action) bool {
	return a.Role == authz.RoleClinician && g == GroupIntake
}

func TestInsurerSex(t *testing.T) {
	ctx := context.Background()
	log := audit.NewMemoryStore()
	svc, err := New(NewMemoryStore(), visible{}, allowed, audit.NewWriter(log), func() time.Time { return time.Unix(0, 0) })
	if err != nil {
		t.Fatal(err)
	}
	c := authz.Actor{TenantID: tenant, UserID: clin, Role: authz.RoleClinician, MFAVerified: true}
	if s, err := svc.InsurerSex(ctx, tenant, c, customer); err != nil || s != "" {
		t.Fatalf("none on file = %q, %v", s, err)
	}
	if err := svc.SetInsurerSex(ctx, tenant, c, customer, "X"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad value = %v", err)
	}
	if err := svc.SetInsurerSex(ctx, tenant, c, customer, SexFemale); err != nil {
		t.Fatal(err)
	}
	if s, err := svc.InsurerSex(ctx, tenant, c, customer); err != nil || s != SexFemale {
		t.Fatalf("read back = %q, %v", s, err)
	}
	if s, err := svc.InsurerSexForJob(ctx, authz.SystemJob{Name: "SYNTH"}, tenant, customer); err != nil || s != SexFemale {
		t.Fatalf("job read = %q, %v", s, err)
	}
	d := authz.Actor{TenantID: tenant, UserID: desk, Role: authz.RoleFrontDesk, MFAVerified: true}
	if _, err := svc.InsurerSex(ctx, tenant, d, customer); !errors.Is(err, ErrNotFound) {
		t.Errorf("front desk read = %v", err)
	}
	other := c
	other.TenantID = "6a6a6a6a-0000-4000-8000-000000000002"
	if err := svc.SetInsurerSex(ctx, tenant, other, customer, SexMale); !errors.Is(err, ErrNotFound) {
		t.Errorf("other tenant write = %v", err)
	}
	events, _ := log.All(ctx, tenant)
	for _, e := range events {
		if e.ObjectID != customer || e.ObjectType != ObjectType {
			t.Errorf("event = %+v", e)
		}
	}
	RegisterFields()
	if got, _ := phiguard.ClassOf(FieldInsurerSex); got != phiguard.P2 {
		t.Errorf("class = %v", got)
	}
	if _, err := New(nil, nil, nil, nil, nil); err == nil {
		t.Error("New with nothing")
	}
}
