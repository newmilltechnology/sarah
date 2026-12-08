package clspg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/migrate"
	cls "newmill-platform/internal/modules/classes"
	clsmigrations "newmill-platform/internal/modules/classes/migrations"
	"newmill-platform/internal/tenancy"
	coremigrations "newmill-platform/server/migrations"
)

func TestNewNeedsAPool(t *testing.T) {
	if _, err := New(nil, true); err == nil {
		t.Fatal("no pool")
	}
}

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	owner, app := testPools(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, clsmigrations.FS)
	if err != nil {
		t.Fatalf("merge migrations: %v", err)
	}
	if err := migrate.Up(ctx, owner, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := tenancy.WithTenant(ctx, owner, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
				tenant, []string{"SYNTH-cls-a", "SYNTH-cls-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}
	store, err := New(app, true)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	by := newID(t)
	ev := func(obj, id string) audit.Event {
		return audit.Event{TenantID: tenantA, ActorUserID: by, Action: obj + ".test", ObjectType: obj, ObjectID: id,
			Outcome: "allowed", Source: "classes", At: at}
	}
	c := cls.Class{ID: newID(t), TenantID: tenantA, Title: "SYNTH Swim 1", Location: "SYNTH Pool", StaffIDs: []string{by},
		Capacity: 8, PerStaff: 1, LevelRef: newID(t), Active: true, Version: 1, CreatedAt: at, UpdatedAt: at}
	if err := store.InsertClass(ctx, c, ev(cls.ObjectClass, c.ID)); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	got, err := store.Class(ctx, tenantA, c.ID)
	if err != nil || got.Cap() != 1 || len(got.StaffIDs) != 1 || got.LevelRef != c.LevelRef {
		t.Fatalf("class %+v %v", got, err)
	}
	ss := cls.Session{ID: newID(t), TenantID: tenantA, ClassID: c.ID, StartsAt: at.Add(24 * time.Hour), Minutes: 45,
		Status: cls.SessionScheduled, Version: 1}
	if err := store.InsertSessions(ctx, tenantA, []cls.Session{ss}, ev(cls.ObjectClass, c.ID)); err != nil {
		t.Fatalf("sessions: %v", err)
	}
	seat := func(attendee, guardian string) cls.Seat {
		return cls.Seat{ID: newID(t), TenantID: tenantA, SessionID: ss.ID, ClassID: c.ID, AttendeeRef: attendee, GuardianRef: guardian,
			Version: 1, CreatedAt: at, UpdatedAt: at}
	}
	child, parent := newID(t), newID(t)
	a, err := store.Book(ctx, seat(child, parent), 1, ev(cls.ObjectSeat, ""))
	if err != nil || a.Status != cls.SeatBooked {
		t.Fatalf("book %+v %v", a, err)
	}
	if _, err := store.Book(ctx, seat(child, ""), 1, ev(cls.ObjectSeat, "")); !errors.Is(err, cls.ErrConflict) {
		t.Fatalf("twice: %v", err)
	}
	b, err := store.Book(ctx, seat(newID(t), ""), 1, ev(cls.ObjectSeat, ""))
	if err != nil || b.Status != cls.SeatWaiting {
		t.Fatalf("waitlist %+v %v", b, err)
	}
	a.Status, a.Version = cls.SeatCancelled, 2
	promoted, err := store.CancelSeat(ctx, a, 1, at, ev(cls.ObjectSeat, a.ID))
	if err != nil || len(promoted) != 1 || promoted[0].ID != b.ID || promoted[0].Status != cls.SeatBooked {
		t.Fatalf("cancel %+v %v", promoted, err)
	}
	roster, err := store.Roster(ctx, tenantA, ss.ID)
	if err != nil || len(roster) != 2 || roster[0].ID != b.ID || roster[1].GuardianRef != parent {
		t.Fatalf("roster %+v %v", roster, err)
	}
	if got, err := store.Session(ctx, tenantA, ss.ID); err != nil || got.Booked != 1 || got.Waiting != 0 {
		t.Fatalf("session %+v %v", got, err)
	}
	if mine, err := store.AttendeeSeats(ctx, tenantA, []string{child}, at, at.Add(48*time.Hour)); err != nil || len(mine) != 1 {
		t.Fatalf("attendee seats %d %v", len(mine), err)
	}
	if _, err := store.Class(ctx, tenantB, c.ID); !errors.Is(err, cls.ErrNotFound) {
		t.Fatalf("other business %v", err)
	}
	if err := tenancy.WithTenant(ctx, app, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM classes_seats WHERE id = $1`, b.ID)
		return err
	}); err == nil {
		t.Fatal("app deleted a seat")
	}
}
