package custsvc

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
)

func TestGetClientReturnsTheWholeRecordToWhoMaySeeIt(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	c, err := svc.GetCustomer(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if err != nil || c.ID != clientAID || c.PreferredName != prefName || c.LegalName == "" {
		t.Fatalf("GetCustomer = %v, %v", c.ID, err)
	}
	c.ContactPrefs.Channels = append(c.ContactPrefs.Channels, custapi.ChannelSMS)
	again, _ := svc.GetCustomer(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if len(again.ContactPrefs.Channels) == len(c.ContactPrefs.Channels) {
		t.Error("changing a returned record changed the store")
	}
	if _, err := svc.GetCustomer(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clientAID); !errors.Is(err, custapi.ErrNotFound) {
		t.Fatalf("clinician off the team = %v; want ErrNotFound", err)
	}
}
