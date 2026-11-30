// Package clinicallayer is what the clinical layer adds to the neutral
// customers base: its words for a customer, its ban on erasing, its
// permission grants (the clinician rows and the intake and consent_status
// groups, exactly as the customers table held them before the split), the
// care-team assignment rule, the care-team check other modules ask, and the
// claim patient built from the customer's details. It holds no database.
package clinicallayer

import (
	"context"
	"errors"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/claims/x837"
	"newmill-platform/internal/modules/clinical/clinicalapi"
	"newmill-platform/internal/modules/clinical/profiles"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
	"newmill-platform/internal/modules/scheduling/schedapi"
	"newmill-platform/internal/phiguard"
)

// The clinical groups of a customer record.
const (
	// GroupIntake is the intake answers together with the consents signed
	// alongside them.
	GroupIntake = profiles.GroupIntake
	// GroupConsentStatus is the consent status alone, without the answers.
	GroupConsentStatus custperm.Group = "consent_status"
)

// Words are the clinic's words for a customer.
var Words = custapi.Words{One: "client", Many: "clients", Former: "Former client", InactiveLabel: "Discharged"}

// EraseReason is why the clinical layer forbids erasing a customer.
const EraseReason = "clinical records are kept for the retention period"

// Grants returns the clinical layer's grants: every row the customers table
// held before the split for the intake and consent_status groups, and every
// clinician row.
func Grants() []custperm.Grant {
	admin, clin, desk := authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk
	r, w, up, ar := custperm.ActionRead, custperm.ActionWrite, custperm.ActionUpload, custperm.ActionArchive
	return []custperm.Grant{
		{Role: admin, Group: GroupIntake, Action: r},
		{Role: admin, Group: GroupConsentStatus, Action: r},
		{Role: admin, Group: GroupIntake, Action: ar},
		{Role: admin, Group: GroupConsentStatus, Action: ar},

		{Role: clin, Group: custperm.GroupContact, Action: r, NeedsAssignment: true},
		{Role: clin, Group: custperm.GroupContact, Action: w, NeedsAssignment: true},
		{Role: clin, Group: GroupIntake, Action: r, NeedsAssignment: true},
		{Role: clin, Group: GroupIntake, Action: w, NeedsAssignment: true},
		{Role: clin, Group: GroupConsentStatus, Action: r, NeedsAssignment: true},
		{Role: clin, Group: custperm.GroupDocuments, Action: r, NeedsAssignment: true},
		{Role: clin, Group: custperm.GroupDocuments, Action: w, NeedsAssignment: true},
		{Role: clin, Group: custperm.GroupDocuments, Action: up, NeedsAssignment: true},

		{Role: desk, Group: GroupConsentStatus, Action: r},
	}
}

// Registry is the part of the customers registry (custsvc.Registry) the
// clinical layer registers with.
type Registry interface {
	SetWords(custapi.Words) error
	ForbidErase(reason string) error
	AddPermissions([]custperm.Grant) error
	SetAssignment(func(tenantID, userID, customerID string) bool) error
}

// Register adds the clinical layer to the customers base: its words, its
// ban on erasing, its grants, and assigned as the assignment rule.
func Register(reg Registry, assigned func(tenantID, userID, customerID string) bool) error {
	if reg == nil || assigned == nil {
		return errors.New("clinicallayer: registry and assignment rule are required")
	}
	if err := reg.SetWords(Words); err != nil {
		return err
	}
	if err := reg.ForbidErase(EraseReason); err != nil {
		return err
	}
	if err := reg.AddPermissions(Grants()); err != nil {
		return err
	}
	return reg.SetAssignment(assigned)
}

// TeamSource loads the care team of one clinician in a tenant, as an
// authz.Policy (pgpolicy.Source.PolicyFor).
type TeamSource interface {
	PolicyFor(ctx context.Context, tenantID, clinicianID string) (authz.Policy, error)
}

// Assignment is the assignment rule over the care team: userID is assigned
// to customerID while on its care team. A failed read is not assigned. The
// rule has no context of its own (the registry's signature), so it reads
// with context.Background.
func Assignment(src TeamSource) func(tenantID, userID, customerID string) bool {
	return func(tenantID, userID, customerID string) bool {
		if src == nil {
			return false
		}
		p, err := src.PolicyFor(context.Background(), tenantID, userID)
		return err == nil && p.CareTeam != nil && p.CareTeam.OnCareTeam(tenantID, userID, customerID)
	}
}

// Policies supplies a tenant's policy, care team included.
type Policies interface {
	Policy(ctx context.Context, tenantID string) (authz.Policy, error)
}

// CareTeamCheck is the clinical layer's clinicalapi.CareTeam.
type CareTeamCheck struct {
	Customers custapi.Reader
	Policies  Policies
}

var _ clinicalapi.CareTeam = CareTeamCheck{}

// IsOnCareTeam implements clinicalapi.CareTeam: the customers module's
// Exists for the actor first (audited there), then the tenant's care team.
func (c CareTeamCheck) IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, customerID string) (bool, error) {
	if c.Customers == nil || c.Policies == nil {
		return false, custapi.ErrNotFound
	}
	if err := c.Customers.Exists(ctx, tenantID, actor, customerID); err != nil {
		return false, err
	}
	p, err := c.Policies.Policy(ctx, tenantID)
	if err != nil {
		return false, &phiguard.ClientError{Code: phiguard.ErrInternal}
	}
	return p.CareTeam != nil && p.CareTeam.OnCareTeam(tenantID, clinicianID, customerID), nil
}

// ClaimJob is the system job ClaimPatient reads as.
var ClaimJob = authz.SystemJob{Name: "clinical.claimpatients"}

// InsurerSexes is the profile service's system read.
type InsurerSexes interface {
	InsurerSexForJob(ctx context.Context, job authz.SystemJob, tenantID, customerID string) (string, error)
}

// ClaimPatients is the clinical layer's clinicalapi.ClaimPatients.
type ClaimPatients struct {
	Details custapi.JobDetailReader
	Sexes   InsurerSexes
}

var _ clinicalapi.ClaimPatients = ClaimPatients{}

// ClaimPatient implements clinicalapi.ClaimPatients: the customer's details
// as an 837 person (Last the family name, First the given name, Middle the
// middle name, the suffix, the date of birth, and the address with Region
// as State and PostalCode as Zip), with the insurer sex as Sex, "U" when
// none is on file. Both reads are audited as ClaimJob. P1/P2 data: never
// log the result.
func (p ClaimPatients) ClaimPatient(ctx context.Context, tenantID, customerID string) (x837.Person, error) {
	if p.Details == nil || p.Sexes == nil {
		return x837.Person{}, custapi.ErrNotFound
	}
	d, err := p.Details.GetDetailsForJob(ctx, ClaimJob, tenantID, customerID)
	if err != nil {
		return x837.Person{}, err
	}
	sex, err := p.Sexes.InsurerSexForJob(ctx, ClaimJob, tenantID, customerID)
	if err != nil {
		return x837.Person{}, err
	}
	return Person(d, sex), nil
}

// Person maps a customer's details and insurer sex to an 837 person.
func Person(d custapi.Details, sex string) x837.Person {
	if !profiles.ValidSex(sex) {
		sex = profiles.SexUnknown
	}
	a := d.Address
	return x837.Person{Last: d.FamilyName, First: d.GivenName, Middle: d.MiddleName, Suffix: d.Suffix,
		DateOfBirth: d.DateOfBirth, Sex: sex,
		Address: x837.Address{Line1: a.Line1, Line2: a.Line2, City: a.City, State: a.Region, Zip: a.PostalCode}}
}

// SchedulingWords are the clinic's words for scheduling's things.
var SchedulingWords = schedapi.Words{
	Staff: "Clinician", StaffPlural: "Clinicians", Customer: "Client", CustomerPlural: "Clients",
	BookableType: "Appointment type", Appointment: "Appointment",
}
