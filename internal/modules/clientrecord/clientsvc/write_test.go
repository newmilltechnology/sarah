package clientsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/phiguard"
)

const (
	writeTenant      = "a1b2c3d4-1111-4222-8333-444455556666"
	writeOtherTenant = "b2c3d4e5-2222-4333-9444-555566667777"
	writeClientID    = "c3d4e5f6-3333-4444-8555-666677778888"
	writeMissingID   = "d4e5f6a7-4444-4555-8666-777788889999"

	writeAdminUser     = "SYNTH-user-admin"
	writeFrontDeskUser = "SYNTH-user-front"
	writeClinOnUser    = "SYNTH-user-clin-on"
	writeClinOffUser   = "SYNTH-user-clin-off"

	writeLegalName = "Riven SYNTH-Ashgrove"
	writePrefName  = "Riven"
	writeEmail     = "riven.ashgrove@example.invalid"
	writePhone     = "+1-555-0142"
)

func writeClient() clientrecord.Client {
	return clientrecord.Client{
		ID:            writeClientID,
		TenantID:      writeTenant,
		LegalName:     writeLegalName,
		PreferredName: writePrefName,
		Email:         writeEmail,
		Phone:         writePhone,
		ContactPrefs: clientrecord.ContactPrefs{
			Channels: []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS},
		},
		Status:    clientapi.StatusActive,
		CreatedAt: time.Date(2026, 11, 1, 9, 30, 0, 123456000, time.UTC),
		Synthetic: true,
	}
}

func writeClientInput() clientrecord.Client {
	c := writeClient()
	c.ID = ""
	c.TenantID = ""
	c.CreatedAt = time.Time{}
	c.UpdatedAt = time.Time{}
	return c
}

func writeActor(role authz.Role, userID string) authz.Actor {
	return authz.Actor{TenantID: writeTenant, UserID: userID, Role: role, MFAVerified: true}
}

func writeNewTestService(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	ct := fakeCareTeam{links: map[[3]string]bool{
		{writeTenant, writeClinOnUser, writeClientID}: true,
	}}
	store := NewMemoryStore()
	if err := store.Put(writeClient()); err != nil {
		t.Fatalf("Put write client: %v", err)
	}
	auditStore := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{careTeam: ct}, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, store, auditStore
}

func writeUUIDV4(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, b := range []byte(s) {
		switch i {
		case 8, 13, 18, 23:
			if b != '-' {
				return false
			}
			continue
		}
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return s[14] == '4' && (s[19] == '8' || s[19] == '9' || s[19] == 'a' || s[19] == 'b')
}

func TestWriteCreateAdminAndFrontDesk(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		role authz.Role
		user string
	}{
		{"admin", authz.RoleAdmin, writeAdminUser},
		{"front_desk", authz.RoleFrontDesk, writeFrontDeskUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, auditStore := writeNewTestService(t)
			before := len(store.items)
			id, err := svc.CreateClient(ctx, writeTenant, writeActor(tc.role, tc.user), writeClientInput())
			if err != nil {
				t.Fatalf("CreateClient: %v", err)
			}
			if !writeUUIDV4(id) {
				t.Fatalf("id = %q, want canonical uuid v4", id)
			}
			if len(store.items) != before+1 {
				t.Fatalf("store items = %d, want %d", len(store.items), before+1)
			}
			stored, found, err := store.Get(ctx, writeTenant, id)
			if err != nil || !found {
				t.Fatalf("Get created client: found=%v err=%v", found, err)
			}
			if stored.ID != id || stored.TenantID != writeTenant {
				t.Errorf("stored ID/TenantID = %q/%q", stored.ID, stored.TenantID)
			}
			if stored.Status != clientapi.StatusActive {
				t.Errorf("Status = %q, want active", stored.Status)
			}
			if stored.ArchivedAt != nil {
				t.Error("ArchivedAt is not nil for a new client")
			}
			if !stored.Synthetic {
				t.Error("Synthetic is false for a new client")
			}
			if stored.LegalName != writeLegalName {
				t.Errorf("LegalName = %q, want synthetic name", stored.LegalName)
			}
			if stored.CreatedAt.IsZero() || stored.UpdatedAt.IsZero() {
				t.Error("CreatedAt or UpdatedAt is zero")
			}
			if stored.CreatedAt.Location() != time.UTC || stored.UpdatedAt.Location() != time.UTC {
				t.Error("CreatedAt or UpdatedAt is not UTC")
			}
			if stored.CreatedAt.Nanosecond()%1000 != 0 || stored.UpdatedAt.Nanosecond()%1000 != 0 {
				t.Error("CreatedAt or UpdatedAt has sub-microsecond digits")
			}

			events, err := auditStore.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			e := events[0]
			if e.Action != "client_record.create" || e.Outcome != "allowed" || e.ObjectID != id {
				t.Errorf("audit event = action %q outcome %q objectID %q", e.Action, e.Outcome, e.ObjectID)
			}
		})
	}
}

func TestWriteCreateClinicianForbidden(t *testing.T) {
	ctx := context.Background()
	svc, store, auditStore := writeNewTestService(t)
	before := len(store.items)
	id, err := svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleClinician, writeClinOnUser), writeClientInput())
	if err != nil {
		if code := phiguard.ClientOf(err).Code; code != phiguard.ErrForbidden {
			t.Fatalf("client code = %q, want forbidden", code)
		}
	} else {
		t.Fatal("CreateClient by clinician returned nil error")
	}
	if id != "" {
		t.Errorf("id = %q, want empty on a refused create", id)
	}
	if len(store.items) != before {
		t.Errorf("store items = %d, want unchanged %d", len(store.items), before)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Action != "client_record.create" || events[0].Outcome != "denied" || events[0].ObjectID != "" {
		t.Errorf("audit event = action %q outcome %q objectID %q", events[0].Action, events[0].Outcome, events[0].ObjectID)
	}
}

func TestWriteCreateInvalidRecord(t *testing.T) {
	ctx := context.Background()
	svc, store, auditStore := writeNewTestService(t)
	before := len(store.items)
	c := writeClientInput()
	c.LegalName = ""
	id, err := svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), c)
	if err != nil {
		if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInvalid {
			t.Fatalf("client code = %q, want invalid", code)
		}
	} else {
		t.Fatal("CreateClient(invalid) returned nil error")
	}
	if id != "" {
		t.Errorf("id = %q, want empty on a refused create", id)
	}
	if len(store.items) != before {
		t.Errorf("store items = %d, want unchanged %d", len(store.items), before)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Action != "client_record.create" || events[0].Outcome != "denied" {
		t.Errorf("audit event = action %q outcome %q", events[0].Action, events[0].Outcome)
	}
	if !writeUUIDV4(events[0].ObjectID) {
		t.Errorf("ObjectID = %q, want the new uuid even though the record was refused", events[0].ObjectID)
	}
}

func TestWriteCreateNonSyntheticRefused(t *testing.T) {
	ctx := context.Background()
	svc, store, auditStore := writeNewTestService(t)
	before := len(store.items)
	c := writeClientInput()
	c.Synthetic = false
	id, err := svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), c)
	if err != nil {
		if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInvalid {
			t.Fatalf("client code = %q, want invalid", code)
		}
	} else {
		t.Fatal("CreateClient(non-synthetic) returned nil error")
	}
	if id != "" {
		t.Errorf("id = %q, want empty on a refused create", id)
	}
	if len(store.items) != before {
		t.Errorf("store items = %d, want unchanged %d", len(store.items), before)
	}
	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 || events[0].Outcome != "denied" {
		t.Errorf("audit events = %d, outcome %q", len(events), events[0].Outcome)
	}
}

func TestWriteMemoryStoreInsertRefusalsAndCopies(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()

	nonSynthetic := writeClient()
	nonSynthetic.Synthetic = false
	if err := m.Insert(ctx, nonSynthetic); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("Insert(non-synthetic) err = %v, want ErrNotSynthetic", err)
	}

	c := writeClient()
	if err := m.Insert(ctx, c); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := m.Insert(ctx, c); !errors.Is(err, ErrExists) {
		t.Fatalf("Insert(duplicate) err = %v, want ErrExists", err)
	}

	c.ContactPrefs.Channels[0] = "tampered"
	got, found, err := m.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if got.ContactPrefs.Channels[0] == "tampered" {
		t.Error("Insert did not store a private copy")
	}
	if got.Synthetic != true {
		t.Error("stored client lost Synthetic")
	}
}

func TestWriteUpdateAssignedClinicianKeepsImmutableFields(t *testing.T) {
	ctx := context.Background()
	svc, store, auditStore := writeNewTestService(t)
	base := writeClient()
	base.CreatedAt = time.Date(2026, 11, 1, 9, 30, 0, 123456000, time.UTC)
	if err := store.Put(base); err != nil {
		t.Fatalf("Put base: %v", err)
	}

	caller := writeClient()
	caller.LegalName = "Changed SYNTH-Ashgrove"
	caller.PreferredName = "Changed"
	caller.Email = "changed@example.invalid"
	caller.Status = clientrecord.StatusArchived
	arch := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	caller.ArchivedAt = &arch
	caller.CreatedAt = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	caller.TenantID = writeOtherTenant
	caller.Synthetic = false

	if err := svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleClinician, writeClinOnUser), caller); err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}

	stored, found, err := store.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get after update: found=%v err=%v", found, err)
	}
	if stored.LegalName != caller.LegalName || stored.PreferredName != caller.PreferredName || stored.Email != caller.Email {
		t.Errorf("mutable fields were not replaced: %+v", stored)
	}
	if stored.ID != writeClientID || stored.TenantID != writeTenant {
		t.Errorf("ID/TenantID = %q/%q, want immutable stored values", stored.ID, stored.TenantID)
	}
	if stored.Status != clientapi.StatusActive {
		t.Errorf("Status = %q, want stored active", stored.Status)
	}
	if stored.ArchivedAt != nil {
		t.Error("ArchivedAt was replaced instead of kept nil")
	}
	if !stored.CreatedAt.Equal(base.CreatedAt) {
		t.Errorf("CreatedAt = %v, want stored %v", stored.CreatedAt, base.CreatedAt)
	}
	if !stored.Synthetic {
		t.Error("Synthetic was replaced instead of kept true")
	}
	if stored.UpdatedAt.IsZero() || stored.UpdatedAt.Location() != time.UTC ||
		stored.UpdatedAt.Nanosecond()%1000 != 0 {
		t.Errorf("UpdatedAt = %v, want current UTC cut to microseconds", stored.UpdatedAt)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Action != "client_record.update" || events[0].Outcome != "allowed" || events[0].ObjectID != writeClientID {
		t.Errorf("audit event = action %q outcome %q objectID %q", events[0].Action, events[0].Outcome, events[0].ObjectID)
	}
}

type writeCountingStore struct {
	base        *MemoryStore
	mu          sync.Mutex
	getCalls    int
	insertCalls int
	updateCalls int
	statusCalls int
}

func (s *writeCountingStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	s.mu.Lock()
	s.getCalls++
	s.mu.Unlock()
	return s.base.Get(ctx, tenantID, clientID)
}

func (s *writeCountingStore) Insert(ctx context.Context, c clientrecord.Client) error {
	s.mu.Lock()
	s.insertCalls++
	s.mu.Unlock()
	return s.base.Insert(ctx, c)
}

func (s *writeCountingStore) UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error) {
	s.mu.Lock()
	s.updateCalls++
	s.mu.Unlock()
	return s.base.UpdateDetails(ctx, c)
}

func (s *writeCountingStore) SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error) {
	s.mu.Lock()
	s.statusCalls++
	s.mu.Unlock()
	return s.base.SetStatus(ctx, tenantID, clientID, from, to, at)
}

func (s *writeCountingStore) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getCalls + s.insertCalls + s.updateCalls + s.statusCalls
}

func TestWriteUpdateUnassignedClinicianNotFoundAndStoreNotRead(t *testing.T) {
	ctx := context.Background()
	base := NewMemoryStore()
	if err := base.Put(writeClient()); err != nil {
		t.Fatalf("Put: %v", err)
	}
	store := &writeCountingStore{base: base}
	auditStore := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	err = svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleClinician, writeClinOffUser), writeClient())
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Fatalf("UpdateDetails err = %v, want ErrNotFound", err)
	}
	if store.total() != 0 {
		t.Errorf("store calls = %d, want none for a denied actor", store.total())
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 || events[0].Outcome != "denied" {
		t.Errorf("audit events = %d, outcome %q", len(events), events[0].Outcome)
	}
}

func TestWriteUpdateArchivedClient(t *testing.T) {
	ctx := context.Background()
	svc, store, auditStore := writeNewTestService(t)
	archived := writeClient()
	archived.Status = clientrecord.StatusArchived
	at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	archived.ArchivedAt = &at
	if err := store.Put(archived); err != nil {
		t.Fatalf("Put archived: %v", err)
	}

	caller := writeClient()
	caller.LegalName = "Changed SYNTH-Ashgrove"
	err := svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), caller)
	if !errors.Is(err, ErrArchived) {
		t.Fatalf("UpdateDetails(archived) err = %v, want ErrArchived", err)
	}
	stored, found, err := store.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusArchived || stored.LegalName != writeLegalName {
		t.Errorf("stored client changed: status %q legalName %q", stored.Status, stored.LegalName)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 || events[0].Outcome != "denied" {
		t.Errorf("audit events = %d, outcome %q", len(events), events[0].Outcome)
	}
}

type writeArchiveDuringUpdateStore struct {
	base      *MemoryStore
	archiveAt time.Time
}

func (s *writeArchiveDuringUpdateStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	return s.base.Get(ctx, tenantID, clientID)
}

func (s *writeArchiveDuringUpdateStore) Insert(ctx context.Context, c clientrecord.Client) error {
	return s.base.Insert(ctx, c)
}

func (s *writeArchiveDuringUpdateStore) UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error) {
	if _, err := s.base.SetStatus(ctx, c.TenantID, c.ID, clientrecord.StatusActive, clientrecord.StatusArchived, s.archiveAt); err != nil {
		return false, err
	}
	return s.base.UpdateDetails(ctx, c)
}

func (s *writeArchiveDuringUpdateStore) SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error) {
	return s.base.SetStatus(ctx, tenantID, clientID, from, to, at)
}

func TestWriteUpdateArchivedBetweenGetAndStore(t *testing.T) {
	ctx := context.Background()
	base := NewMemoryStore()
	if err := base.Put(writeClient()); err != nil {
		t.Fatalf("Put: %v", err)
	}
	archiveAt := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	store := &writeArchiveDuringUpdateStore{base: base, archiveAt: archiveAt}
	auditStore := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	caller := writeClient()
	caller.LegalName = "Changed SYNTH-Ashgrove"
	caller.PreferredName = "Changed"
	caller.Email = "changed@example.invalid"
	err = svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), caller)
	if !errors.Is(err, ErrArchived) {
		t.Fatalf("UpdateDetails err = %v, want ErrArchived", err)
	}

	stored, found, err := base.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusArchived {
		t.Errorf("Status = %q, want archived after the race", stored.Status)
	}
	if stored.LegalName != writeLegalName || stored.PreferredName != writePrefName || stored.Email != writeEmail {
		t.Errorf("mutable fields changed: legalName %q preferredName %q email %q", stored.LegalName, stored.PreferredName, stored.Email)
	}
	if len(stored.ContactPrefs.Channels) != 2 ||
		stored.ContactPrefs.Channels[0] != clientapi.ChannelEmail ||
		stored.ContactPrefs.Channels[1] != clientapi.ChannelSMS {
		t.Errorf("ContactPrefs.Channels = %v, want unchanged email and sms", stored.ContactPrefs.Channels)
	}
	if stored.ContactPrefs.AllowVoicemail {
		t.Error("AllowVoicemail changed from false to true")
	}
	if stored.EmergencyContact != (clientrecord.EmergencyContact{}) {
		t.Errorf("EmergencyContact = %v, want unchanged empty", stored.EmergencyContact)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(events))
	}
	if events[0].Action != "client_record.update" || events[0].Outcome != "denied" || events[0].ObjectID != writeClientID {
		t.Errorf("audit event = %+v", events[0])
	}
}

func TestWriteMemoryStoreUpdateArchivedRefused(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	archived := writeClient()
	archived.Status = clientrecord.StatusArchived
	at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	archived.ArchivedAt = &at
	archived.EmergencyContact = clientrecord.EmergencyContact{
		Name:         "SYNTH-Elder Bede",
		Relationship: "SYNTH-relationship",
		Phone:        "+1-555-555-0202",
	}
	if err := m.Insert(ctx, archived); err != nil {
		t.Fatalf("Insert archived: %v", err)
	}

	caller := writeClient()
	caller.LegalName = "Changed SYNTH-Ashgrove"
	caller.PreferredName = "Changed"
	caller.Email = "changed@example.invalid"
	caller.ContactPrefs = clientrecord.ContactPrefs{
		Channels:       []clientapi.Channel{clientapi.ChannelSMS},
		AllowVoicemail: true,
	}
	caller.EmergencyContact = clientrecord.EmergencyContact{
		Name:         "SYNTH-New Contact",
		Relationship: "",
		Phone:        "+1-555-555-0299",
	}
	ok, err := m.UpdateDetails(ctx, caller)
	if err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}
	if ok {
		t.Fatal("UpdateDetails on an archived client returned true, want false")
	}

	stored, found, err := m.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusArchived {
		t.Errorf("Status = %q, want unchanged archived", stored.Status)
	}
	if stored.ArchivedAt == nil || !stored.ArchivedAt.Equal(*archived.ArchivedAt) {
		t.Errorf("ArchivedAt = %v, want unchanged %v", stored.ArchivedAt, archived.ArchivedAt)
	}
	if stored.LegalName != writeLegalName || stored.PreferredName != writePrefName || stored.Email != writeEmail {
		t.Errorf("mutable fields changed: legalName %q preferredName %q email %q", stored.LegalName, stored.PreferredName, stored.Email)
	}
	if len(stored.ContactPrefs.Channels) != 2 ||
		stored.ContactPrefs.Channels[0] != clientapi.ChannelEmail ||
		stored.ContactPrefs.Channels[1] != clientapi.ChannelSMS {
		t.Errorf("ContactPrefs.Channels = %v, want unchanged email and sms", stored.ContactPrefs.Channels)
	}
	if stored.ContactPrefs.AllowVoicemail {
		t.Error("AllowVoicemail changed from false to true")
	}
	if stored.EmergencyContact != archived.EmergencyContact {
		t.Errorf("EmergencyContact = %v, want unchanged %v", stored.EmergencyContact, archived.EmergencyContact)
	}
}

func TestWriteStatusAdminAllowedMoves(t *testing.T) {
	ctx := context.Background()
	admin := writeActor(authz.RoleAdmin, writeAdminUser)
	moves := []struct {
		name string
		from clientrecord.Status
		to   clientrecord.Status
	}{
		{"active_to_discharged", clientrecord.StatusActive, clientrecord.StatusDischarged},
		{"active_to_archived", clientrecord.StatusActive, clientrecord.StatusArchived},
		{"discharged_to_active", clientrecord.StatusDischarged, clientrecord.StatusActive},
		{"discharged_to_archived", clientrecord.StatusDischarged, clientrecord.StatusArchived},
		{"archived_to_active", clientrecord.StatusArchived, clientrecord.StatusActive},
	}
	for _, mv := range moves {
		t.Run(mv.name, func(t *testing.T) {
			svc, store, auditStore := writeNewTestService(t)
			base := writeClient()
			base.Status = mv.from
			if mv.from == clientrecord.StatusArchived {
				at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
				base.ArchivedAt = &at
			}
			if err := store.Put(base); err != nil {
				t.Fatalf("Put base: %v", err)
			}

			if err := svc.SetStatus(ctx, writeTenant, admin, writeClientID, mv.to); err != nil {
				t.Fatalf("SetStatus: %v", err)
			}
			stored, found, err := store.Get(ctx, writeTenant, writeClientID)
			if err != nil || !found {
				t.Fatalf("Get: found=%v err=%v", found, err)
			}
			if stored.Status != mv.to {
				t.Errorf("Status = %q, want %q", stored.Status, mv.to)
			}
			if mv.to == clientrecord.StatusArchived {
				if stored.ArchivedAt == nil {
					t.Error("ArchivedAt is nil after archiving")
				}
			} else if stored.ArchivedAt != nil {
				t.Error("ArchivedAt is not nil after a non-archive status")
			}
			if stored.UpdatedAt.IsZero() || stored.UpdatedAt.Location() != time.UTC ||
				stored.UpdatedAt.Nanosecond()%1000 != 0 {
				t.Errorf("UpdatedAt = %v, want current UTC cut to microseconds", stored.UpdatedAt)
			}

			events, err := auditStore.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 || events[0].Action != "client_record.status" ||
				events[0].Outcome != "allowed" || events[0].ObjectID != writeClientID {
				t.Errorf("audit event = %+v", events[0])
			}
		})
	}
}

func TestWriteStatusAdminRefusesInvalidTransition(t *testing.T) {
	ctx := context.Background()
	admin := writeActor(authz.RoleAdmin, writeAdminUser)
	cases := []struct {
		name string
		from clientrecord.Status
		to   clientrecord.Status
	}{
		{"active_to_active", clientrecord.StatusActive, clientrecord.StatusActive},
		{"archived_to_discharged", clientrecord.StatusArchived, clientrecord.StatusDischarged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, auditStore := writeNewTestService(t)
			base := writeClient()
			base.Status = tc.from
			if tc.from == clientrecord.StatusArchived {
				at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
				base.ArchivedAt = &at
			}
			if err := store.Put(base); err != nil {
				t.Fatalf("Put base: %v", err)
			}

			err := svc.SetStatus(ctx, writeTenant, admin, writeClientID, tc.to)
			if !errors.Is(err, clientrecord.ErrInvalidTransition) {
				t.Fatalf("SetStatus err = %v, want ErrInvalidTransition", err)
			}
			stored, found, err := store.Get(ctx, writeTenant, writeClientID)
			if err != nil || !found {
				t.Fatalf("Get: found=%v err=%v", found, err)
			}
			if stored.Status != tc.from {
				t.Errorf("Status = %q, want unchanged %q", stored.Status, tc.from)
			}

			events, err := auditStore.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 || events[0].Outcome != "denied" || events[0].ObjectID != writeClientID {
				t.Errorf("audit event = %+v", events[0])
			}
		})
	}
}

func TestWriteStatusForbiddenRoles(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		role authz.Role
		user string
	}{
		{"front_desk", authz.RoleFrontDesk, writeFrontDeskUser},
		{"clinician_on_team", authz.RoleClinician, writeClinOnUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, auditStore := writeNewTestService(t)
			err := svc.SetStatus(ctx, writeTenant, writeActor(tc.role, tc.user), writeClientID, clientrecord.StatusDischarged)
			if err != nil {
				if code := phiguard.ClientOf(err).Code; code != phiguard.ErrForbidden {
					t.Fatalf("client code = %q, want forbidden", code)
				}
			} else {
				t.Fatal("SetStatus returned nil error for a forbidden role")
			}
			stored, found, err := store.Get(ctx, writeTenant, writeClientID)
			if err != nil || !found {
				t.Fatalf("Get: found=%v err=%v", found, err)
			}
			if stored.Status != clientapi.StatusActive {
				t.Errorf("Status = %q, want unchanged active", stored.Status)
			}
			events, err := auditStore.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 || events[0].Action != "client_record.status" ||
				events[0].Outcome != "denied" || events[0].ObjectID != writeClientID {
				t.Errorf("audit event = %+v", events[0])
			}
		})
	}
}

type writeStaleStore struct {
	c clientrecord.Client
}

func (s *writeStaleStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	return cloneClient(s.c), true, nil
}

func (s *writeStaleStore) Insert(ctx context.Context, c clientrecord.Client) error {
	_ = ctx
	_ = c
	return nil
}

func (s *writeStaleStore) UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error) {
	_ = ctx
	_ = c
	return false, nil
}

func (s *writeStaleStore) SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	_ = from
	_ = to
	_ = at
	return false, nil
}

func TestWriteStatusStaleFromConflict(t *testing.T) {
	ctx := context.Background()
	store := &writeStaleStore{c: writeClient()}
	auditStore := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}, audit.NewWriter(auditStore))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	err = svc.SetStatus(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientID, clientrecord.StatusDischarged)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("SetStatus err = %v, want ErrConflict", err)
	}
	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 || events[0].Outcome != "denied" || events[0].ObjectID != writeClientID {
		t.Errorf("audit event = %+v", events[0])
	}
}

func TestWriteArchiveSetsAndReactivationClearsArchivedAt(t *testing.T) {
	ctx := context.Background()
	admin := writeActor(authz.RoleAdmin, writeAdminUser)
	svc, store, _ := writeNewTestService(t)

	if err := svc.SetStatus(ctx, writeTenant, admin, writeClientID, clientrecord.StatusArchived); err != nil {
		t.Fatalf("archive: %v", err)
	}
	stored, found, err := store.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get after archive: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusArchived || stored.ArchivedAt == nil {
		t.Errorf("after archive: status %q ArchivedAt %v", stored.Status, stored.ArchivedAt)
	}

	if err := svc.SetStatus(ctx, writeTenant, admin, writeClientID, clientrecord.StatusActive); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	stored, found, err = store.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get after reactivate: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusActive || stored.ArchivedAt != nil {
		t.Errorf("after reactivate: status %q ArchivedAt %v", stored.Status, stored.ArchivedAt)
	}
}

func writeNewSpyService(t *testing.T) (*Service, *writeCountingStore, *countingPolicies, *spyAuditStore) {
	t.Helper()
	base := NewMemoryStore()
	store := &writeCountingStore{base: base}
	pol := newCountingPolicies(fakeCareTeam{links: map[[3]string]bool{
		{writeTenant, writeClinOnUser, writeClientID}: true,
	}})
	spy := newSpyAuditStore()
	svc, err := New(store, pol, audit.NewWriter(spy))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, store, pol, spy
}

func TestWriteCrossTenantAnswersAndAudit(t *testing.T) {
	ctx := context.Background()
	a := writeActor(authz.RoleAdmin, writeAdminUser)
	cases := []struct {
		name     string
		action   string
		objectID string
		call     func(svc *Service) (string, error)
	}{
		{"create", "client_record.create", "", func(svc *Service) (string, error) {
			return svc.CreateClient(ctx, writeOtherTenant, a, writeClientInput())
		}},
		{"update", "client_record.update", writeClientID, func(svc *Service) (string, error) {
			return "", svc.UpdateDetails(ctx, writeOtherTenant, a, writeClient())
		}},
		{"status", "client_record.status", writeClientID, func(svc *Service) (string, error) {
			return "", svc.SetStatus(ctx, writeOtherTenant, a, writeClientID, clientrecord.StatusDischarged)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := writeNewSpyService(t)
			id, err := tc.call(svc)
			if !errors.Is(err, clientapi.ErrNotFound) {
				t.Fatalf("err = %v, want clientapi.ErrNotFound", err)
			}
			if id != "" {
				t.Errorf("id = %q, want empty", id)
			}

			events, err := spy.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All(actor tenant): %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events in the actor's chain = %d, want 1", len(events))
			}
			e := events[0]
			if e.TenantID != writeTenant || e.ActorUserID != writeAdminUser ||
				e.Action != tc.action || e.Outcome != "cross_tenant_denied" || e.ObjectID != tc.objectID {
				t.Errorf("audit event = %+v", e)
			}

			other, err := spy.All(ctx, writeOtherTenant)
			if err != nil {
				t.Fatalf("audit All(requested tenant): %v", err)
			}
			if len(other) != 0 {
				t.Errorf("audit events in the requested tenant's chain = %d, want none", len(other))
			}
			if store.total() != 0 || pol.total() != 0 {
				t.Errorf("store calls = %d, Policy calls = %d, want none", store.total(), pol.total())
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestWriteNoTenantAnswersNoAudit(t *testing.T) {
	ctx := context.Background()
	ghost := authz.Actor{UserID: writeAdminUser, Role: authz.RoleAdmin, MFAVerified: true}
	cases := []struct {
		name string
		call func(svc *Service) (string, error)
	}{
		{"create", func(svc *Service) (string, error) {
			return svc.CreateClient(ctx, writeTenant, ghost, writeClientInput())
		}},
		{"update", func(svc *Service) (string, error) {
			return "", svc.UpdateDetails(ctx, writeTenant, ghost, writeClient())
		}},
		{"status", func(svc *Service) (string, error) {
			return "", svc.SetStatus(ctx, writeTenant, ghost, writeClientID, clientrecord.StatusDischarged)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := writeNewSpyService(t)
			id, err := tc.call(svc)
			if !errors.Is(err, clientapi.ErrNotFound) {
				t.Fatalf("err = %v, want clientapi.ErrNotFound", err)
			}
			if id != "" {
				t.Errorf("id = %q, want empty", id)
			}
			if written := spy.written(); len(written) != 0 {
				t.Errorf("audit events written = %d, want none", len(written))
			}
			if chains := spy.tenants(); len(chains) != 0 {
				t.Errorf("chains written = %v, want none", chains)
			}
			if store.total() != 0 || pol.total() != 0 {
				t.Errorf("store calls = %d, Policy calls = %d, want none", store.total(), pol.total())
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestWriteStoreWithoutWriteStoreInternal(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		action   string
		objectID string
		call     func(svc *Service) (string, error)
	}{
		{"create", "client_record.create", "", func(svc *Service) (string, error) {
			return svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientInput())
		}},
		{"update", "client_record.update", writeClientID, func(svc *Service) (string, error) {
			return "", svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClient())
		}},
		{"status", "client_record.status", writeClientID, func(svc *Service) (string, error) {
			return "", svc.SetStatus(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientID, clientrecord.StatusDischarged)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, store, pol, spy := newSpyService(t)
			id, err := tc.call(svc)
			if err != nil {
				if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
					t.Fatalf("client code = %q, want internal", code)
				}
			} else {
				t.Fatal("call over a Store without WriteStore returned nil error")
			}
			if id != "" {
				t.Errorf("id = %q, want empty", id)
			}
			if store.total() != 0 || pol.total() != 0 {
				t.Errorf("store calls = %d, Policy calls = %d, want none", store.total(), pol.total())
			}

			events, err := spy.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			e := events[0]
			if e.Action != tc.action || e.Outcome != "error" || e.ObjectID != tc.objectID {
				t.Errorf("audit event = %+v", e)
			}
			verifyEveryChain(t, spy)
		})
	}
}

type writeFailingStore struct {
	c         clientrecord.Client
	insertErr error
	getErr    error
	updateErr error
	statusErr error
}

func (s *writeFailingStore) Get(ctx context.Context, tenantID, clientID string) (clientrecord.Client, bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	if s.getErr != nil {
		return clientrecord.Client{}, false, s.getErr
	}
	return cloneClient(s.c), true, nil
}

func (s *writeFailingStore) Insert(ctx context.Context, c clientrecord.Client) error {
	_ = ctx
	_ = c
	return s.insertErr
}

func (s *writeFailingStore) UpdateDetails(ctx context.Context, c clientrecord.Client) (bool, error) {
	_ = ctx
	_ = c
	return false, s.updateErr
}

func (s *writeFailingStore) SetStatus(ctx context.Context, tenantID, clientID string, from, to clientrecord.Status, at time.Time) (bool, error) {
	_ = ctx
	_ = tenantID
	_ = clientID
	_ = from
	_ = to
	_ = at
	return false, s.statusErr
}

func TestWriteFailingStoreInternal(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		action   string
		objectID string
		store    *writeFailingStore
		call     func(svc *Service) (string, error)
	}{
		{"create", "client_record.create", "", &writeFailingStore{insertErr: errors.New("SYNTH insert down")}, func(svc *Service) (string, error) {
			return svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientInput())
		}},
		{"update", "client_record.update", writeClientID, &writeFailingStore{c: writeClient(), getErr: errors.New("SYNTH get down")}, func(svc *Service) (string, error) {
			return "", svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClient())
		}},
		{"status", "client_record.status", writeClientID, &writeFailingStore{c: writeClient(), statusErr: errors.New("SYNTH status down")}, func(svc *Service) (string, error) {
			return "", svc.SetStatus(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientID, clientrecord.StatusDischarged)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := newSpyAuditStore()
			svc, err := New(tc.store, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}, audit.NewWriter(spy))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			id, err := tc.call(svc)
			if err != nil {
				if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
					t.Fatalf("client code = %q, want internal", code)
				}
			} else {
				t.Fatal("call over a failing store returned nil error")
			}
			if id != "" {
				t.Errorf("id = %q, want empty", id)
			}

			events, err := spy.All(ctx, writeTenant)
			if err != nil {
				t.Fatalf("audit All: %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			e := events[0]
			if e.Action != tc.action || e.Outcome != "error" {
				t.Errorf("audit event = %+v", e)
			}
			if tc.name == "create" {
				if !writeUUIDV4(e.ObjectID) {
					t.Errorf("create error event ObjectID = %q, want the generated uuid", e.ObjectID)
				}
			} else if e.ObjectID != tc.objectID {
				t.Errorf("audit event ObjectID = %q, want %q", e.ObjectID, tc.objectID)
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestWriteFailingAuditInternal(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		role authz.Role
		user string
		call func(svc *Service) error
	}{
		{"create_admin", authz.RoleAdmin, writeAdminUser, func(svc *Service) error {
			_, err := svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientInput())
			return err
		}},
		{"update_admin", authz.RoleAdmin, writeAdminUser, func(svc *Service) error {
			return svc.UpdateDetails(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClient())
		}},
		{"status_admin", authz.RoleAdmin, writeAdminUser, func(svc *Service) error {
			return svc.SetStatus(ctx, writeTenant, writeActor(authz.RoleAdmin, writeAdminUser), writeClientID, clientrecord.StatusDischarged)
		}},
		{"create_clinician_denied", authz.RoleClinician, writeClinOnUser, func(svc *Service) error {
			_, err := svc.CreateClient(ctx, writeTenant, writeActor(authz.RoleClinician, writeClinOnUser), writeClientInput())
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			if err := store.Put(writeClient()); err != nil {
				t.Fatalf("Put: %v", err)
			}
			spy := newSpyAuditStore()
			spy.fail = true
			svc, err := New(store, fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{
				{writeTenant, writeClinOnUser, writeClientID}: true,
			}}}, audit.NewWriter(spy))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			err = tc.call(svc)
			if err == nil {
				t.Fatal("call over a failing audit store returned nil error")
			}
			if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
				t.Errorf("client code = %q, want internal", code)
			}
			if written := spy.written(); len(written) != 0 {
				t.Errorf("audit events written = %d, want none", len(written))
			}
			verifyEveryChain(t, spy)
		})
	}
}

func TestWriteAuditCarriesNoPHI(t *testing.T) {
	ctx := context.Background()
	svc, _, auditStore := writeNewTestService(t)
	admin := writeActor(authz.RoleAdmin, writeAdminUser)

	createdID, err := svc.CreateClient(ctx, writeTenant, admin, writeClientInput())
	if err != nil {
		t.Fatalf("CreateClient: %v", err)
	}
	updated := writeClient()
	updated.LegalName = "Changed SYNTH-Ashgrove"
	updated.Email = "changed@example.invalid"
	if err := svc.UpdateDetails(ctx, writeTenant, admin, updated); err != nil {
		t.Fatalf("UpdateDetails: %v", err)
	}
	if err := svc.SetStatus(ctx, writeTenant, admin, writeClientID, clientrecord.StatusArchived); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}

	events, err := auditStore.All(ctx, writeTenant)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("audit events = %d, want 3", len(events))
	}
	sensitive := []string{
		writeLegalName, writePrefName, writeEmail, writePhone,
		"Changed SYNTH-Ashgrove", "changed@example.invalid",
	}
	statusValues := []string{
		string(clientapi.StatusActive),
		string(clientapi.StatusDischarged),
		string(clientapi.StatusArchived),
	}
	for _, e := range events {
		fields := map[string]string{
			"TenantID":    e.TenantID,
			"ActorUserID": e.ActorUserID,
			"Action":      e.Action,
			"ObjectType":  e.ObjectType,
			"ObjectID":    e.ObjectID,
			"Outcome":     e.Outcome,
			"Source":      e.Source,
			"PrevHash":    e.PrevHash,
			"Hash":        e.Hash,
		}
		for name, val := range fields {
			for _, s := range sensitive {
				if strings.Contains(val, s) {
					t.Errorf("event field %s (%q) contains sensitive value %q", name, val, s)
				}
			}
			for _, s := range statusValues {
				if strings.Contains(val, s) {
					t.Errorf("event field %s (%q) contains status value %q", name, val, s)
				}
			}
		}
		if e.ObjectType != "client_record" || e.Source != "clientsvc" {
			t.Errorf("ObjectType/Source = %q/%q", e.ObjectType, e.Source)
		}
	}
	if events[0].Action != "client_record.create" || events[0].ObjectID != createdID {
		t.Errorf("create event = %+v", events[0])
	}
	if events[1].Action != "client_record.update" || events[1].ObjectID != writeClientID {
		t.Errorf("update event = %+v", events[1])
	}
	if events[2].Action != "client_record.status" || events[2].ObjectID != writeClientID {
		t.Errorf("status event = %+v", events[2])
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestWriteMemoryStoreSetStatusStaleFrom(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryStore()
	if err := m.Insert(ctx, writeClient()); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	ok, err := m.SetStatus(ctx, writeTenant, writeClientID, clientrecord.StatusDischarged, clientrecord.StatusActive, time.Now().UTC())
	if err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if ok {
		t.Error("SetStatus with a stale from status returned true, want false")
	}
	stored, found, err := m.Get(ctx, writeTenant, writeClientID)
	if err != nil || !found {
		t.Fatalf("Get: found=%v err=%v", found, err)
	}
	if stored.Status != clientrecord.StatusActive {
		t.Errorf("Status = %q, want unchanged active", stored.Status)
	}
}
