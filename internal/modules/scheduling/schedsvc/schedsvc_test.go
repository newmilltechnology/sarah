package schedsvc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientapi/clientapitest"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// Synthetic fixtures. The client ids are the clientapitest seed's fake uuids;
// every appointment carries Synthetic true and uses fake uuid strings.
const (
	tenantID     = clientapitest.SeedTenantID
	otherTenant  = "0b7e1c9a-9d2f-4c6e-8a3b-5f0d1e2c3a41"
	activeClient = clientapitest.SeedClientAveryID
	discharged   = clientapitest.SeedClientBriarID
	archived     = clientapitest.SeedClientCorinID
	hiddenClient = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c04"

	adminUser     = "11111111-1111-4111-8111-111111111111"
	frontDeskUser = "22222222-2222-4222-8222-222222222222"
	clinOwnUser   = "33333333-3333-4333-8333-333333333333"
	clinOtherUser = "44444444-4444-4444-8444-444444444444"

	apptBookedID     = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	apptOwnID        = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	apptColleagueID  = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	apptExistingID   = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	apptRoomID       = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	apptRoomBookedID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaab"
	apptFinalID      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbc"
	apptBookMixID    = "cccccccc-cccc-4ccc-8ccc-cccccccccccd"
	missingApptID    = "ffffffff-ffff-4fff-8fff-ffffffffffff"

	typeID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	roomID = "dddddddd-dddd-4ddd-8ddd-ddddddddddd0"

	hiddenName = "SYNTH Client Hidden"
)

var base = time.Date(2026, time.November, 5, 14, 0, 0, 0, time.UTC)

func newAppt(id, staffID, customerRef string, start time.Time, status scheduling.Status, room string) scheduling.Appointment {
	return scheduling.Appointment{
		ID:          id,
		TenantID:    tenantID,
		StaffID:     staffID,
		CustomerRef: customerRef,
		TypeID:      typeID,
		RoomID:      room,
		Start:       start,
		End:         start.Add(time.Hour),
		Status:      status,
		Synthetic:   true,
		CreatedAt:   start.Add(-72 * time.Hour),
		UpdatedAt:   start.Add(-72 * time.Hour),
	}
}

func actor(role authz.Role, userID string) authz.Actor {
	return authz.Actor{TenantID: tenantID, UserID: userID, Role: role, MFAVerified: true}
}

func disabledActor(role authz.Role, userID string) authz.Actor {
	a := actor(role, userID)
	a.Disabled = true
	return a
}

// fakeCareTeam answers OnCareTeam from a fixed set of synthetic links.
type fakeCareTeam struct {
	links map[[3]string]bool
}

func (ct fakeCareTeam) OnCareTeam(tenantID, clinicianUserID, customerRef string) bool {
	return ct.links[[3]string{tenantID, clinicianUserID, customerRef}]
}

type fakePolicies struct {
	careTeam authz.CareTeam
}

func (p fakePolicies) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	_ = ctx
	return authz.Policy{
		Tenant:   switches.Tenant{ID: tenantID, Switches: switches.Defaults()},
		CareTeam: p.careTeam,
	}, nil
}

type fixture struct {
	svc        *Service
	store      *MemoryStore
	auditStore *audit.MemoryStore
	reader     *clientapitest.Fake
}

func newFixture(t *testing.T, now time.Time) fixture {
	t.Helper()
	fake := clientapitest.NewFake()
	if err := fake.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if err := fake.AddClient(tenantID, hiddenClient, hiddenName, clientapi.StatusActive); err != nil {
		t.Fatalf("AddClient hidden: %v", err)
	}

	admin := actor(authz.RoleAdmin, adminUser)
	front := actor(authz.RoleFrontDesk, frontDeskUser)
	clin := actor(authz.RoleClinician, clinOwnUser)

	for _, c := range []string{activeClient, discharged, archived} {
		if err := fake.GrantVisibility(tenantID, admin, c); err != nil {
			t.Fatalf("GrantVisibility admin %s: %v", c, err)
		}
	}
	if err := fake.GrantVisibility(tenantID, front, activeClient); err != nil {
		t.Fatalf("GrantVisibility front: %v", err)
	}
	if err := fake.GrantVisibility(tenantID, clin, activeClient); err != nil {
		t.Fatalf("GrantVisibility clinician: %v", err)
	}
	if err := fake.AddCareTeamLink(tenantID, clinOwnUser, activeClient); err != nil {
		t.Fatalf("AddCareTeamLink: %v", err)
	}

	store := NewMemoryStore()
	auditStore := audit.NewMemoryStore()
	pol := fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{
		{tenantID, clinOwnUser, activeClient}: true,
	}}}
	svc, err := New(store, pol, audit.NewWriter(auditStore), fake, func() time.Time { return now })
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return fixture{svc: svc, store: store, auditStore: auditStore, reader: fake}
}

func requireEvent(t *testing.T, auditStore *audit.MemoryStore, tenantID string) audit.Event {
	t.Helper()
	events, err := auditStore.All(context.Background(), tenantID)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want exactly 1", len(events))
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
	return events[0]
}

type failAuditStore struct{}

func (failAuditStore) Last(ctx context.Context, tenantID string) (audit.Event, bool, error) {
	_ = ctx
	_ = tenantID
	return audit.Event{}, false, nil
}

func (failAuditStore) Append(ctx context.Context, e audit.Event) error {
	_ = ctx
	_ = e
	return errors.New("SYNTH audit down")
}

func (failAuditStore) All(ctx context.Context, tenantID string) ([]audit.Event, error) {
	_ = ctx
	_ = tenantID
	return nil, nil
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	store := NewMemoryStore()
	pol := fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{}}}
	writer := audit.NewWriter(audit.NewMemoryStore())
	reader := clientapitest.NewFake()
	clock := func() time.Time { return base }

	cases := []struct {
		name string
		new  func() (*Service, error)
	}{
		{"nil_store", func() (*Service, error) { return New(nil, pol, writer, reader, clock) }},
		{"nil_policies", func() (*Service, error) { return New(store, nil, writer, reader, clock) }},
		{"nil_writer", func() (*Service, error) { return New(store, pol, nil, reader, clock) }},
		{"nil_reader", func() (*Service, error) { return New(store, pol, writer, nil, clock) }},
		{"nil_clock", func() (*Service, error) { return New(store, pol, writer, reader, nil) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, err := c.new()
			if !errors.Is(err, ErrMissingDependency) {
				t.Errorf("New(%s) = %v, %v; want ErrMissingDependency", c.name, svc, err)
			}
			if svc != nil {
				t.Errorf("New(%s) returned a service, want nil", c.name)
			}
		})
	}

	svc, err := New(store, pol, writer, reader, clock)
	if err != nil || svc == nil {
		t.Fatalf("New with every dependency = %v, %v; want service, nil", svc, err)
	}
}

func TestMemoryStoreRejectsNonSynthetic(t *testing.T) {
	m := NewMemoryStore()
	a := newAppt(apptBookedID, clinOwnUser, activeClient, base, scheduling.Booked, "")
	a.Synthetic = false
	if err := m.Put(a); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("Put(non-synthetic) = %v, want ErrNotSynthetic", err)
	}
	if err := m.Create(context.Background(), a); !errors.Is(err, ErrNotSynthetic) {
		t.Fatalf("Create(non-synthetic) = %v, want ErrNotSynthetic", err)
	}
	if _, found, err := m.Get(context.Background(), tenantID, a.ID); found || err != nil {
		t.Fatalf("Get after refused Put = found %v, err %v; want false, nil", found, err)
	}
}

func TestMemoryStoreConcurrentUse(t *testing.T) {
	m := NewMemoryStore()
	a := newAppt(apptBookedID, clinOwnUser, activeClient, base, scheduling.Booked, "")
	if err := m.Put(a); err != nil {
		t.Fatalf("initial Put: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				if err := m.Put(a); err != nil {
					t.Errorf("concurrent Put: %v", err)
				}
				return
			}
			if _, found, err := m.Get(context.Background(), tenantID, apptBookedID); err != nil || !found {
				t.Errorf("concurrent Get: found %v, err %v", found, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestBookRoles(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		actor     authz.Actor
		clinician string
		wantOK    bool
	}{
		{"admin", actor(authz.RoleAdmin, adminUser), clinOtherUser, true},
		{"front_desk", actor(authz.RoleFrontDesk, frontDeskUser), clinOtherUser, true},
		{"clinician_own", actor(authz.RoleClinician, clinOwnUser), clinOwnUser, true},
		{"clinician_colleague", actor(authz.RoleClinician, clinOwnUser), clinOtherUser, false},
		{"disabled_admin", disabledActor(authz.RoleAdmin, adminUser), clinOtherUser, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			a := newAppt(apptBookedID, c.clinician, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
			got, err := f.svc.Book(ctx, c.actor, a)
			if c.wantOK {
				if err != nil {
					t.Fatalf("Book = %v, want nil", err)
				}
				if got.ID != a.ID || got.Status != scheduling.Booked {
					t.Errorf("Book returned %q/%q, want %q/%q", got.ID, got.Status, a.ID, scheduling.Booked)
				}
				return
			}
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("Book = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestMoveCancelAttendanceRoles(t *testing.T) {
	ctx := context.Background()
	own := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	col := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, "")

	methods := []struct {
		name   string
		target string
		call   func(svc *Service, a authz.Actor) error
	}{
		{"move", apptColleagueID, func(svc *Service, a authz.Actor) error {
			_, err := svc.Move(ctx, a, apptColleagueID, base.Add(10*time.Hour), base.Add(11*time.Hour))
			return err
		}},
		{"cancel", apptColleagueID, func(svc *Service, a authz.Actor) error {
			_, err := svc.Cancel(ctx, a, apptColleagueID)
			return err
		}},
		{"attendance", apptColleagueID, func(svc *Service, a authz.Actor) error {
			_, err := svc.MarkAttendance(ctx, a, apptColleagueID, true)
			return err
		}},
	}

	cases := []struct {
		name   string
		actor  authz.Actor
		target string
		wantOK bool
	}{
		{"admin_on_colleague", actor(authz.RoleAdmin, adminUser), apptColleagueID, true},
		{"front_desk_on_colleague", actor(authz.RoleFrontDesk, frontDeskUser), apptColleagueID, true},
		{"clinician_own", actor(authz.RoleClinician, clinOwnUser), apptOwnID, true},
		{"clinician_colleague", actor(authz.RoleClinician, clinOwnUser), apptColleagueID, false},
		{"disabled_admin", disabledActor(authz.RoleAdmin, adminUser), apptColleagueID, false},
	}
	for _, m := range methods {
		for _, c := range cases {
			t.Run(m.name+"_"+c.name, func(t *testing.T) {
				f := newFixture(t, base)
				if err := f.store.Put(own); err != nil {
					t.Fatalf("Put own: %v", err)
				}
				if err := f.store.Put(col); err != nil {
					t.Fatalf("Put colleague: %v", err)
				}
				var err error
				if c.name == "clinician_own" {
					switch m.name {
					case "move":
						_, err = f.svc.Move(ctx, c.actor, c.target, base.Add(8*time.Hour), base.Add(9*time.Hour))
					case "cancel":
						_, err = f.svc.Cancel(ctx, c.actor, c.target)
					case "attendance":
						_, err = f.svc.MarkAttendance(ctx, c.actor, c.target, true)
					}
				} else {
					err = m.call(f.svc, c.actor)
				}
				if c.wantOK {
					if err != nil {
						t.Fatalf("%s = %v, want nil", m.name, err)
					}
					return
				}
				if !errors.Is(err, ErrNotFound) {
					t.Errorf("%s = %v, want ErrNotFound", m.name, err)
				}
			})
		}
	}
}

func TestBookRefusesClientCases(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		client string
	}{
		{"unseen_client", hiddenClient},
		{"archived_client", archived},
		{"discharged_client", discharged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			a := newAppt(apptBookedID, clinOtherUser, c.client, base.Add(2*time.Hour), scheduling.Booked, "")
			_, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), a)
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("Book(%s) = %v, want ErrNotFound", c.name, err)
			}
		})
	}
}

func TestConflictClinician(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	existing := newAppt(apptExistingID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	if err := f.store.Put(existing); err != nil {
		t.Fatalf("Put existing: %v", err)
	}

	overlapping := newAppt(apptBookedID, clinOwnUser, activeClient, base.Add(2*time.Hour+30*time.Minute), scheduling.Booked, "")
	_, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), overlapping)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping clinician Book = %v, want ErrConflict", err)
	}
	if errors.Is(err, ErrInvalid) {
		t.Errorf("conflict error also matches ErrInvalid, want distinct values")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInvalid {
		t.Errorf("conflict client code = %q, want %q", code, phiguard.ErrInvalid)
	}
}

func TestConflictTouchingIsAllowed(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	existing := newAppt(apptExistingID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	if err := f.store.Put(existing); err != nil {
		t.Fatalf("Put existing: %v", err)
	}

	touching := newAppt(apptBookedID, clinOwnUser, activeClient, existing.End, scheduling.Booked, "")
	if _, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), touching); err != nil {
		t.Errorf("touching Book = %v, want nil", err)
	}
}

func TestConflictRoom(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	existing := newAppt(apptRoomID, clinOtherUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, roomID)
	if err := f.store.Put(existing); err != nil {
		t.Fatalf("Put existing: %v", err)
	}

	overlapping := newAppt(apptRoomBookedID, clinOwnUser, activeClient, base.Add(2*time.Hour+30*time.Minute), scheduling.Booked, roomID)
	_, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), overlapping)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping room Book = %v, want ErrConflict", err)
	}
}

func TestMarkAttendanceStatuses(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		attended bool
		want     scheduling.Status
	}{
		{"attended", true, scheduling.Attended},
		{"no_show", false, scheduling.NoShow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			a := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
			if err := f.store.Put(a); err != nil {
				t.Fatalf("Put: %v", err)
			}
			got, err := f.svc.MarkAttendance(ctx, actor(authz.RoleAdmin, adminUser), a.ID, c.attended)
			if err != nil {
				t.Fatalf("MarkAttendance = %v", err)
			}
			if got.Status != c.want {
				t.Errorf("MarkAttendance status = %q, want %q", got.Status, c.want)
			}
		})
	}
}

func TestCancelWindow(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		now  time.Time
		want scheduling.Status
	}{
		{"inside_window_late", base.Add(-time.Hour), scheduling.LateCancelled},
		{"outside_window_cancelled", base.Add(-25 * time.Hour), scheduling.Cancelled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.now)
			a := newAppt(apptOwnID, clinOwnUser, activeClient, base, scheduling.Booked, "")
			if err := f.store.Put(a); err != nil {
				t.Fatalf("Put: %v", err)
			}
			got, err := f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), a.ID)
			if err != nil {
				t.Fatalf("Cancel = %v", err)
			}
			if got.Status != c.want {
				t.Errorf("Cancel status = %q, want %q", got.Status, c.want)
			}
		})
	}
}

func TestCancelFinalStatusIsInvalid(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	a := newAppt(apptFinalID, clinOwnUser, activeClient, base, scheduling.Cancelled, "")
	if err := f.store.Put(a); err != nil {
		t.Fatalf("Put: %v", err)
	}
	_, err := f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), a.ID)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Cancel final status = %v, want ErrInvalid", err)
	}
	if errors.Is(err, ErrConflict) {
		t.Errorf("invalid error also matches ErrConflict, want distinct values")
	}
}

func TestMoveRefusesFinalStatuses(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		status scheduling.Status
	}{
		{"cancelled", scheduling.Cancelled},
		{"late_cancelled", scheduling.LateCancelled},
		{"no_show", scheduling.NoShow},
		{"attended", scheduling.Attended},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			a := newAppt(apptFinalID, clinOwnUser, activeClient, base.Add(2*time.Hour), c.status, "")
			if err := f.store.Put(a); err != nil {
				t.Fatalf("Put final appointment: %v", err)
			}

			got, err := f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), a.ID, base.Add(8*time.Hour), base.Add(9*time.Hour))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Move final status %q = %v, want ErrInvalid", c.status, err)
			}
			if got != (scheduling.Appointment{}) {
				t.Errorf("Move returned %+v, want zero", got)
			}

			e := requireEvent(t, f.auditStore, tenantID)
			if e.Outcome != "denied" {
				t.Errorf("Outcome = %q, want %q", e.Outcome, "denied")
			}
			if e.Action != auditActionMove {
				t.Errorf("Action = %q, want %q", e.Action, auditActionMove)
			}
			if e.ObjectID != a.ID {
				t.Errorf("ObjectID = %q, want %q", e.ObjectID, a.ID)
			}

			stored, found, err := f.store.Get(ctx, tenantID, a.ID)
			if err != nil {
				t.Fatalf("Get stored appointment: %v", err)
			}
			if !found {
				t.Fatal("stored appointment disappeared")
			}
			if !stored.Start.Equal(a.Start) || !stored.End.Equal(a.End) || stored.Status != a.Status {
				t.Errorf("stored appointment changed: %v..%v %q, want %v..%v %q",
					stored.Start, stored.End, stored.Status, a.Start, a.End, a.Status)
			}
		})
	}
}

func TestMoveBookedAndConfirmedSucceed(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		status scheduling.Status
	}{
		{"booked", scheduling.Booked},
		{"confirmed", scheduling.Confirmed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			a := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), c.status, "")
			if err := f.store.Put(a); err != nil {
				t.Fatalf("Put appointment: %v", err)
			}

			newStart := base.Add(8 * time.Hour)
			newEnd := base.Add(9 * time.Hour)
			got, err := f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), a.ID, newStart, newEnd)
			if err != nil {
				t.Fatalf("Move %q = %v, want nil", c.status, err)
			}
			if !got.Start.Equal(newStart) || !got.End.Equal(newEnd) || got.Status != c.status {
				t.Errorf("Move returned %v..%v %q, want %v..%v %q",
					got.Start, got.End, got.Status, newStart, newEnd, c.status)
			}

			e := requireEvent(t, f.auditStore, tenantID)
			if e.Outcome != "allowed" {
				t.Errorf("Outcome = %q, want %q", e.Outcome, "allowed")
			}

			stored, found, err := f.store.Get(ctx, tenantID, a.ID)
			if err != nil {
				t.Fatalf("Get stored appointment: %v", err)
			}
			if !found {
				t.Fatal("stored appointment disappeared")
			}
			if !stored.Start.Equal(newStart) || !stored.End.Equal(newEnd) || stored.Status != c.status {
				t.Errorf("stored appointment = %v..%v %q, want %v..%v %q",
					stored.Start, stored.End, stored.Status, newStart, newEnd, c.status)
			}
		})
	}
}

func TestMissingAndDeniedShareOneError(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	col := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, "")
	if err := f.store.Put(col); err != nil {
		t.Fatalf("Put colleague: %v", err)
	}

	_, missErr := f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), missingApptID, base.Add(10*time.Hour), base.Add(11*time.Hour))
	_, denyErr := f.svc.Move(ctx, actor(authz.RoleClinician, clinOwnUser), apptColleagueID, base.Add(10*time.Hour), base.Add(11*time.Hour))

	for _, err := range []error{missErr, denyErr} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want errors.Is ErrNotFound", err)
		}
	}
	if missErr.Error() != denyErr.Error() {
		t.Errorf("missing text %q != denied text %q", missErr.Error(), denyErr.Error())
	}
}

func TestAuditOutcomePerCall(t *testing.T) {
	ctx := context.Background()

	type testCase struct {
		name        string
		setup       func(f fixture) error
		call        func(f fixture) error
		wantOutcome string
		wantAction  string
		wantID      string
	}

	cases := []testCase{
		{
			name:  "book_allowed",
			setup: func(f fixture) error { return nil },
			call: func(f fixture) error {
				a := newAppt(apptBookedID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
				_, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), a)
				return err
			},
			wantOutcome: "allowed", wantAction: auditActionBook, wantID: apptBookedID,
		},
		{
			name:  "book_denied_colleague_clinician",
			setup: func(f fixture) error { return nil },
			call: func(f fixture) error {
				a := newAppt(apptBookedID, clinOtherUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
				_, err := f.svc.Book(ctx, actor(authz.RoleClinician, clinOwnUser), a)
				return err
			},
			wantOutcome: "denied", wantAction: auditActionBook, wantID: apptBookedID,
		},
		{
			name:  "book_not_found_hidden_client",
			setup: func(f fixture) error { return nil },
			call: func(f fixture) error {
				a := newAppt(apptBookedID, clinOwnUser, hiddenClient, base.Add(2*time.Hour), scheduling.Booked, "")
				_, err := f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), a)
				return err
			},
			wantOutcome: "not_found", wantAction: auditActionBook, wantID: apptBookedID,
		},
		{
			name: "move_allowed",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, base.Add(8*time.Hour), base.Add(9*time.Hour))
				return err
			},
			wantOutcome: "allowed", wantAction: auditActionMove, wantID: apptOwnID,
		},
		{
			name: "move_denied_colleague_clinician",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.Move(ctx, actor(authz.RoleClinician, clinOwnUser), apptColleagueID, base.Add(8*time.Hour), base.Add(9*time.Hour))
				return err
			},
			wantOutcome: "denied", wantAction: auditActionMove, wantID: apptColleagueID,
		},
		{
			name:  "move_not_found",
			setup: func(f fixture) error { return nil },
			call: func(f fixture) error {
				_, err := f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), missingApptID, base.Add(8*time.Hour), base.Add(9*time.Hour))
				return err
			},
			wantOutcome: "not_found", wantAction: auditActionMove, wantID: missingApptID,
		},
		{
			name: "cancel_allowed",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptOwnID, clinOwnUser, activeClient, base, scheduling.Booked, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID)
				return err
			},
			wantOutcome: "allowed", wantAction: auditActionCancel, wantID: apptOwnID,
		},
		{
			name: "cancel_invalid_final",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptFinalID, clinOwnUser, activeClient, base, scheduling.Cancelled, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), apptFinalID)
				return err
			},
			wantOutcome: "denied", wantAction: auditActionCancel, wantID: apptFinalID,
		},
		{
			name: "attendance_allowed",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.MarkAttendance(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, true)
				return err
			},
			wantOutcome: "allowed", wantAction: auditActionAttendance, wantID: apptOwnID,
		},
		{
			name: "attendance_denied_colleague_clinician",
			setup: func(f fixture) error {
				return f.store.Put(newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, ""))
			},
			call: func(f fixture) error {
				_, err := f.svc.MarkAttendance(ctx, actor(authz.RoleClinician, clinOwnUser), apptColleagueID, true)
				return err
			},
			wantOutcome: "denied", wantAction: auditActionAttendance, wantID: apptColleagueID,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, base)
			if err := c.setup(f); err != nil {
				t.Fatalf("setup: %v", err)
			}
			_ = c.call(f)
			e := requireEvent(t, f.auditStore, tenantID)
			if e.Outcome != c.wantOutcome {
				t.Errorf("Outcome = %q, want %q", e.Outcome, c.wantOutcome)
			}
			if e.Action != c.wantAction {
				t.Errorf("Action = %q, want %q", e.Action, c.wantAction)
			}
			if e.ObjectType != auditObjectType {
				t.Errorf("ObjectType = %q, want %q", e.ObjectType, auditObjectType)
			}
			if e.ObjectID != c.wantID {
				t.Errorf("ObjectID = %q, want %q", e.ObjectID, c.wantID)
			}
			if e.Source != auditSource {
				t.Errorf("Source = %q, want %q", e.Source, auditSource)
			}
			if e.TenantID != tenantID {
				t.Errorf("TenantID = %q, want %q", e.TenantID, tenantID)
			}
		})
	}
}

func TestAuditChainVerifiesAcrossCalls(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	own := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	col := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, "")
	if err := f.store.Put(own); err != nil {
		t.Fatalf("Put own: %v", err)
	}
	if err := f.store.Put(col); err != nil {
		t.Fatalf("Put colleague: %v", err)
	}

	_, _ = f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), newAppt(apptBookMixID, clinOwnUser, activeClient, base.Add(8*time.Hour), scheduling.Booked, ""))
	_, _ = f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, base.Add(10*time.Hour), base.Add(11*time.Hour))
	_, _ = f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), apptColleagueID)
	_, _ = f.svc.MarkAttendance(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, true)
	_, _ = f.svc.Move(ctx, actor(authz.RoleClinician, clinOwnUser), apptColleagueID, base.Add(12*time.Hour), base.Add(13*time.Hour))

	events, err := f.auditStore.All(ctx, tenantID)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("audit events = %d, want 5", len(events))
	}
	if ok, bad := audit.Verify(events); !ok {
		t.Errorf("audit.Verify: not ok at index %d", bad)
	}
}

func TestAuditCarriesNoPHI(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	own := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	col := newAppt(apptColleagueID, clinOtherUser, activeClient, base.Add(4*time.Hour), scheduling.Booked, "")
	final := newAppt(apptFinalID, clinOwnUser, activeClient, base, scheduling.Cancelled, "")
	if err := f.store.Put(own); err != nil {
		t.Fatalf("Put own: %v", err)
	}
	if err := f.store.Put(col); err != nil {
		t.Fatalf("Put colleague: %v", err)
	}
	if err := f.store.Put(final); err != nil {
		t.Fatalf("Put final: %v", err)
	}

	_, _ = f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), newAppt(apptBookedID, clinOwnUser, activeClient, base.Add(6*time.Hour), scheduling.Booked, ""))
	_, _ = f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), newAppt(apptBookMixID, clinOwnUser, hiddenClient, base.Add(7*time.Hour), scheduling.Booked, ""))
	_, _ = f.svc.Book(ctx, actor(authz.RoleAdmin, adminUser), newAppt(apptRoomBookedID, clinOwnUser, archived, base.Add(8*time.Hour), scheduling.Booked, ""))
	_, _ = f.svc.Move(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, base.Add(10*time.Hour), base.Add(11*time.Hour))
	_, _ = f.svc.Cancel(ctx, actor(authz.RoleAdmin, adminUser), apptColleagueID)
	_, _ = f.svc.MarkAttendance(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, true)

	events, err := f.auditStore.All(ctx, tenantID)
	if err != nil {
		t.Fatalf("audit All: %v", err)
	}
	if len(events) != 6 {
		t.Fatalf("audit events = %d, want 6", len(events))
	}
	sensitive := []string{
		activeClient, discharged, archived, hiddenClient,
		"SYNTH Client Avery", "SYNTH Client Briar", "SYNTH Client Corin", hiddenName,
		base.Format(time.RFC3339),
		base.Add(2 * time.Hour).Format(time.RFC3339),
		string(scheduling.Booked), string(scheduling.Confirmed), string(scheduling.Cancelled),
		string(scheduling.LateCancelled), string(scheduling.NoShow), string(scheduling.Attended),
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
				if strings.Contains(val, string(s)) {
					t.Errorf("audit field %s (%q) contains sensitive value %q", name, val, s)
				}
			}
		}
	}
}

func TestAuditWriteFailureStoresNothing(t *testing.T) {
	ctx := context.Background()
	fake := clientapitest.NewFake()
	if err := fake.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if err := fake.GrantVisibility(tenantID, actor(authz.RoleAdmin, adminUser), activeClient); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	store := NewMemoryStore()
	pol := fakePolicies{careTeam: fakeCareTeam{links: map[[3]string]bool{
		{tenantID, clinOwnUser, activeClient}: true,
	}}}
	svc, err := New(store, pol, audit.NewWriter(failAuditStore{}), fake, func() time.Time { return base })
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	book := newAppt(apptBookedID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	got, err := svc.Book(ctx, actor(authz.RoleAdmin, adminUser), book)
	if err == nil {
		t.Fatal("Book over failing audit store: want error, got nil")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("Book client code = %q, want %q", code, phiguard.ErrInternal)
	}
	if got != (scheduling.Appointment{}) {
		t.Errorf("Book returned %+v, want zero", got)
	}
	if _, found, _ := store.Get(ctx, tenantID, apptBookedID); found {
		t.Error("Book stored the appointment despite the failed audit")
	}

	existing := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	if err := store.Put(existing); err != nil {
		t.Fatalf("Put existing: %v", err)
	}
	_, err = svc.Move(ctx, actor(authz.RoleAdmin, adminUser), apptOwnID, base.Add(8*time.Hour), base.Add(9*time.Hour))
	if err == nil {
		t.Fatal("Move over failing audit store: want error, got nil")
	}
	if code := phiguard.ClientOf(err).Code; code != phiguard.ErrInternal {
		t.Errorf("Move client code = %q, want %q", code, phiguard.ErrInternal)
	}
	after, found, _ := store.Get(ctx, tenantID, apptOwnID)
	if !found {
		t.Fatal("existing appointment disappeared")
	}
	if !after.Start.Equal(existing.Start) || !after.End.Equal(existing.End) {
		t.Errorf("Move changed the store despite the failed audit: %v..%v -> %v..%v",
			existing.Start, existing.End, after.Start, after.End)
	}
}

func TestOtherTenantIsNotAllowed(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, base)
	a := newAppt(apptOwnID, clinOwnUser, activeClient, base.Add(2*time.Hour), scheduling.Booked, "")
	if err := f.store.Put(a); err != nil {
		t.Fatalf("Put: %v", err)
	}
	other := authz.Actor{TenantID: otherTenant, UserID: adminUser, Role: authz.RoleAdmin, MFAVerified: true}
	_, err := f.svc.Move(ctx, other, apptOwnID, base.Add(8*time.Hour), base.Add(9*time.Hour))
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("other tenant Move = %v, want ErrNotFound", err)
	}
}
