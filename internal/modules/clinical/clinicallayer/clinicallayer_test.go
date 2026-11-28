package clinicallayer

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/modules/customers/custsvc"
)

const (
	tenant   = "5f5f5f5f-0000-4000-8000-000000000001"
	customer = "5f5f5f5f-0000-4000-8000-0000000000d1"
	clinOn   = "5f5f5f5f-0000-4000-8000-0000000000c1"
)

func TestRegister(t *testing.T) {
	reg := custsvc.NewRegistry()
	if err := Register(reg, func(_, u, c string) bool { return u == clinOn && c == customer }); err != nil {
		t.Fatal(err)
	}
	if reg.Words() != Words || Words.InactiveLabel != "Discharged" || Words.Former != "Former client" {
		t.Fatalf("words = %+v", reg.Words())
	}
	clin := authz.Actor{TenantID: tenant, UserID: clinOn, Role: authz.RoleClinician}
	if !reg.Allowed(clin, tenant, customer, GroupIntake, custperm.ActionWrite) {
		t.Error("clinician on the team cannot write intake")
	}
	off := authz.Actor{TenantID: tenant, UserID: "5f5f5f5f-0000-4000-8000-0000000000c2", Role: authz.RoleClinician}
	if reg.Allowed(off, tenant, customer, custperm.GroupContact, custperm.ActionRead) {
		t.Error("clinician off the team reads contact")
	}
	if err := Register(reg, func(string, string, string) bool { return true }); err == nil {
		t.Error("registered twice")
	}
	if err := Register(nil, nil); err == nil {
		t.Error("nil registry accepted")
	}
}

type details struct {
	d   custapi.Details
	err error
	job authz.SystemJob
}

func (f *details) GetDetailsForJob(_ context.Context, job authz.SystemJob, _, _ string) (custapi.Details, error) {
	f.job = job
	return f.d, f.err
}

type sexes string

func (s sexes) InsurerSexForJob(context.Context, authz.SystemJob, string, string) (string, error) {
	return string(s), nil
}

func TestClaimPatientMapping(t *testing.T) {
	dob := time.Date(1985, 2, 3, 0, 0, 0, 0, time.UTC)
	d := &details{d: custapi.Details{LegalName: "SYNTH Ada Q Lovelace Jr", GivenName: "SYNTH Ada", MiddleName: "Q",
		FamilyName: "Lovelace", Suffix: "JR", DateOfBirth: dob,
		Address: custapi.Address{Line1: "1 SYNTH Way", Line2: "Unit 2", City: "SYNTH City", Region: "HI", PostalCode: "96801"}}}
	got, err := ClaimPatients{Details: d, Sexes: sexes("F")}.ClaimPatient(context.Background(), tenant, customer)
	if err != nil {
		t.Fatal(err)
	}
	want := x837.Person{Last: "Lovelace", First: "SYNTH Ada", Middle: "Q", Suffix: "JR", DateOfBirth: dob, Sex: "F",
		Address: x837.Address{Line1: "1 SYNTH Way", Line2: "Unit 2", City: "SYNTH City", State: "HI", Zip: "96801"}}
	if got != want {
		t.Fatalf("ClaimPatient = %+v\nwant %+v", got, want)
	}
	if d.job != ClaimJob {
		t.Errorf("read as %+v", d.job)
	}
	// No insurer sex on file (or a bad one) is "U".
	for _, s := range []sexes{"", "X"} {
		got, _ := ClaimPatients{Details: d, Sexes: s}.ClaimPatient(context.Background(), tenant, customer)
		if got.Sex != "U" {
			t.Errorf("sex %q -> %q, want U", s, got.Sex)
		}
	}
	d.err = custapi.ErrNotFound
	if _, err := (ClaimPatients{Details: d, Sexes: sexes("M")}).ClaimPatient(context.Background(), tenant, customer); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("unknown customer = %v", err)
	}
	if _, err := (ClaimPatients{}).ClaimPatient(context.Background(), tenant, customer); err == nil {
		t.Error("no sources accepted")
	}
}

type reader struct{ visible bool }

func (r reader) GetSummary(context.Context, string, authz.Actor, string) (custapi.Summary, error) {
	return custapi.Summary{}, nil
}
func (r reader) Channels(context.Context, string, authz.Actor, string) ([]custapi.Channel, error) {
	return nil, nil
}
func (r reader) Exists(context.Context, string, authz.Actor, string) error {
	if !r.visible {
		return custapi.ErrNotFound
	}
	return nil
}

type team struct{}

func (team) OnCareTeam(t, c, r string) bool { return t == tenant && c == clinOn && r == customer }

type pols struct{}

func (pols) Policy(context.Context, string) (authz.Policy, error) {
	return authz.Policy{CareTeam: team{}}, nil
}
func (pols) PolicyFor(context.Context, string, string) (authz.Policy, error) {
	return authz.Policy{CareTeam: team{}}, nil
}

func TestCareTeamCheckAndAssignment(t *testing.T) {
	ctx := context.Background()
	a := authz.Actor{TenantID: tenant, UserID: clinOn, Role: authz.RoleAdmin, MFAVerified: true}
	if on, err := (CareTeamCheck{Customers: reader{true}, Policies: pols{}}).IsOnCareTeam(ctx, tenant, a, clinOn, customer); err != nil || !on {
		t.Fatalf("on team = %v, %v", on, err)
	}
	if on, _ := (CareTeamCheck{Customers: reader{true}, Policies: pols{}}).IsOnCareTeam(ctx, tenant, a, "SYNTH-other", customer); on {
		t.Error("other clinician on team")
	}
	if _, err := (CareTeamCheck{Customers: reader{false}, Policies: pols{}}).IsOnCareTeam(ctx, tenant, a, clinOn, customer); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("hidden customer = %v", err)
	}
	assign := Assignment(pols{})
	if !assign(tenant, clinOn, customer) || assign(tenant, "SYNTH-other", customer) {
		t.Error("assignment rule")
	}
	if Assignment(nil)(tenant, clinOn, customer) {
		t.Error("nil source assigned")
	}
}
