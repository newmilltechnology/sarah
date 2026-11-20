package clientsvc

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
)

func TestReminderAddress(t *testing.T) {
	const (
		sysTenant = "3d3d3d3d-0000-4000-8000-000000000001"
		emailOnly = "3d3d3d3d-0000-4000-8000-0000000000d1"
		inactive  = "3d3d3d3d-0000-4000-8000-0000000000d2"
	)
	ctx := context.Background()
	store := NewMemoryStore()
	put := func(id string, status clientrecord.Status) {
		c := clientrecord.Client{ID: id, TenantID: sysTenant, LegalName: "SYNTH Rem", Email: "synth.rem@example.invalid", Phone: "+1-555-555-0100",
			ContactPrefs: clientrecord.ContactPrefs{Channels: []clientapi.Channel{clientapi.ChannelEmail}}, Status: status, Synthetic: true}
		if err := store.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	put(emailOnly, clientrecord.StatusActive)
	put(inactive, clientrecord.StatusDischarged)
	log := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{}, audit.NewWriter(log))
	if err != nil {
		t.Fatal(err)
	}
	job := authz.SystemJob{Name: "reminders"}
	if a, err := svc.ReminderAddress(ctx, job, sysTenant, emailOnly, clientapi.ChannelEmail); err != nil || a != "synth.rem@example.invalid" {
		t.Fatalf("email = %q, %v", a, err)
	}
	for name, c := range map[string]struct {
		id string
		ch clientapi.Channel
		j  authz.SystemJob
	}{
		"channel not allowed": {emailOnly, clientapi.ChannelSMS, job},
		"not active":          {inactive, clientapi.ChannelEmail, job},
		"unknown client":      {"3d3d3d3d-0000-4000-8000-0000000000d9", clientapi.ChannelEmail, job},
		"no job name":         {emailOnly, clientapi.ChannelEmail, authz.SystemJob{}},
	} {
		if a, err := svc.ReminderAddress(ctx, c.j, sysTenant, c.id, c.ch); !errors.Is(err, clientapi.ErrNotFound) || a != "" {
			t.Errorf("%s = %q, %v", name, a, err)
		}
	}
	all, _ := log.All(ctx, sysTenant)
	if len(all) != 4 {
		t.Fatalf("audit events = %d; want one per call with a job", len(all))
	}
	for _, e := range all {
		if e.Source != "system:reminders" || e.ActorUserID != "" || e.Action != auditAction {
			t.Errorf("event = %+v", e)
		}
		if e.ObjectID == "synth.rem@example.invalid" {
			t.Fatal("an address reached the audit chain")
		}
	}
}
