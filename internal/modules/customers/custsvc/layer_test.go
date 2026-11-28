package custsvc

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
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
