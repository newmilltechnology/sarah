package custsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
)

// testLayerGrants are the clinician rows a clinical layer adds, as custperm
// held them before the split: the tests of this package that exercise a
// clinician on the care team run with them.
var testLayerGrants = []custperm.Grant{
	{Role: authz.RoleClinician, Group: custperm.GroupContact, Action: custperm.ActionRead, NeedsAssignment: true},
	{Role: authz.RoleClinician, Group: custperm.GroupContact, Action: custperm.ActionWrite, NeedsAssignment: true},
	{Role: authz.RoleClinician, Group: custperm.GroupDocuments, Action: custperm.ActionRead, NeedsAssignment: true},
	{Role: authz.RoleClinician, Group: custperm.GroupDocuments, Action: custperm.ActionWrite, NeedsAssignment: true},
	{Role: authz.RoleClinician, Group: custperm.GroupDocuments, Action: custperm.ActionUpload, NeedsAssignment: true},
}

// withTestLayer registers testLayerGrants and an assignment rule that asks
// the tenant policy's care team, as the clinical layer does.
func withTestLayer(t *testing.T, svc *Service, policies Policies) *Service {
	t.Helper()
	reg := svc.Registry()
	if err := reg.AddPermissions(testLayerGrants); err != nil {
		t.Fatalf("AddPermissions: %v", err)
	}
	if err := reg.SetAssignment(func(tenantID, userID, customerID string) bool {
		p, err := policies.Policy(context.Background(), tenantID)
		return err == nil && p.CareTeam != nil && p.CareTeam.OnCareTeam(tenantID, userID, customerID)
	}); err != nil {
		t.Fatalf("SetAssignment: %v", err)
	}
	return svc
}

// MayWriteContact answers from the grants: the base's front desk, a
// layer's trainer once granted, and never a grant that needs assignment.
func TestMayWriteContact(t *testing.T) {
	reg := NewRegistry()
	if err := reg.AddPermissions([]custperm.Grant{
		{Role: authz.RoleTrainer, Group: custperm.GroupContact, Action: custperm.ActionWrite},
		{Role: authz.RoleClinician, Group: custperm.GroupContact, Action: custperm.ActionWrite, NeedsAssignment: true},
	}); err != nil {
		t.Fatal(err)
	}
	for role, want := range map[authz.Role]bool{authz.RoleFrontDesk: true, authz.RoleTrainer: true,
		authz.RoleClinician: false, authz.RoleAttendant: false, authz.RoleVendor: false} {
		if got := reg.MayWriteContact(role); got != want {
			t.Errorf("%s: %v, want %v", role, got, want)
		}
	}
}

// WordMap carries the words /v1/me sends, the default ones until a layer
// sets its own.
func TestWordMap(t *testing.T) {
	reg := NewRegistry()
	if m := reg.WordMap(); m["one"] != "customer" || m["many"] != "customers" {
		t.Fatalf("default WordMap = %v", m)
	}
	if err := reg.SetWords(custapi.Words{One: "member", Many: "members", Former: "Former member", InactiveLabel: "Lapsed"}); err != nil {
		t.Fatal(err)
	}
	if m := reg.WordMap(); m["one"] != "member" || m["many"] != "members" || m["former"] != "Former member" || m["inactive"] != "Lapsed" {
		t.Fatalf("WordMap = %v", m)
	}
}
