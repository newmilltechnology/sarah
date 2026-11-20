package clientsvc

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientapi"
)

func TestGetClientReturnsTheWholeRecordToWhoMaySeeIt(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	c, err := svc.GetClient(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if err != nil || c.ID != clientAID || c.PreferredName != prefName || c.LegalName == "" {
		t.Fatalf("GetClient = %v, %v", c.ID, err)
	}
	c.ContactPrefs.Channels = append(c.ContactPrefs.Channels, clientapi.ChannelSMS)
	again, _ := svc.GetClient(ctx, tenant, actor(authz.RoleAdmin, adminUser), clientAID)
	if len(again.ContactPrefs.Channels) == len(c.ContactPrefs.Channels) {
		t.Error("changing a returned record changed the store")
	}
	if _, err := svc.GetClient(ctx, tenant, actor(authz.RoleClinician, clinOffUser), clientAID); !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("clinician off the team = %v; want ErrNotFound", err)
	}
}
