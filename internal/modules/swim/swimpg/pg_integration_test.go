package swimpg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/swim"
	swimmigrations "newmill-platform/internal/modules/swim/migrations"
	"newmill-platform/internal/tenancy"
	coremigrations "newmill-platform/server/migrations"
)

func TestStoreOverPostgres(t *testing.T) {
	ctx := context.Background()
	owner, app := testPools(ctx, t)
	merged, err := migrate.Merge(coremigrations.FS, swimmigrations.FS)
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
				tenant, []string{"SYNTH-swim-a", "SYNTH-swim-b"}[i])
			return err
		}); err != nil {
			t.Fatalf("tenant: %v", err)
		}
	}
	store := New(app, true)
	if _, found, err := store.Programme(ctx, tenantA); err != nil || found {
		t.Fatalf("empty programme %v %v", found, err)
	}
	at := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	by := newID(t)
	ev := func(tenant, object string) audit.Event {
		return audit.Event{TenantID: tenant, ActorUserID: by, Action: object + ".save", ObjectType: object, ObjectID: tenant,
			Outcome: "allowed", Source: "swim", At: at}
	}
	l1, l2, s1, s2 := newID(t), newID(t), newID(t), newID(t)
	p := swim.Programme{Version: 1, UpdatedBy: by, UpdatedAt: &at, Levels: []swim.Level{
		{ID: l1, Name: "SYNTH Starfish", Ratio: 4, Active: true, Skills: []swim.Skill{{ID: s1, Name: "SYNTH Float", Active: true}}},
		{ID: l2, Name: "SYNTH Turtle", Ratio: 6, Active: true, Skills: []swim.Skill{{ID: s2, Name: "SYNTH Glide", Active: true}}},
	}}
	if err := store.SaveProgramme(ctx, tenantA, p, ev(tenantA, swim.ObjectProgramme)); err != nil {
		t.Fatalf("save programme: %v", err)
	}
	if err := store.SaveProgramme(ctx, tenantA, p, ev(tenantA, swim.ObjectProgramme)); !errors.Is(err, swim.ErrConflict) {
		t.Fatalf("second first save: %v", err)
	}
	// Another business may not take over these ids.
	pb := p
	if err := store.SaveProgramme(ctx, tenantB, pb, ev(tenantB, swim.ObjectProgramme)); err == nil {
		t.Fatal("another business wrote over tenant A's levels")
	}
	got, found, err := store.Programme(ctx, tenantA)
	if err != nil || !found || len(got.Levels) != 2 || got.Levels[0].ID != l1 || len(got.Levels[1].Skills) != 1 {
		t.Fatalf("programme %v %v %+v", found, err, got)
	}
	child, parent := newID(t), newID(t)
	sw := swim.Swimmer{CustomerID: child, LevelID: l1, Guardians: []string{parent}, Version: 1, UpdatedBy: by, UpdatedAt: &at}
	mv := &swim.Move{ID: newID(t), CustomerID: child, Kind: swim.MovePlaced, ToLevel: l1, By: by, At: at}
	if err := store.SaveSwimmer(ctx, tenantA, sw, mv, ev(tenantA, swim.ObjectSwimmer)); err != nil {
		t.Fatalf("save swimmer: %v", err)
	}
	if err := store.SaveSwimmer(ctx, tenantA, sw, nil, ev(tenantA, swim.ObjectSwimmer)); !errors.Is(err, swim.ErrConflict) {
		t.Fatalf("enrolled twice: %v", err)
	}
	if err := store.AddMark(ctx, tenantA, swim.Mark{ID: newID(t), CustomerID: child, SkillID: s1, Mark: swim.MarkAchieved, By: by,
		At: at.Add(time.Minute)}, ev(tenantA, swim.ObjectMark)); err != nil {
		t.Fatalf("add mark: %v", err)
	}
	sw2 := sw
	sw2.Version, sw2.LevelID = 2, l2
	mv2 := &swim.Move{ID: newID(t), CustomerID: child, Kind: swim.MoveUp, FromLevel: l1, ToLevel: l2, By: by, At: at.Add(2 * time.Minute)}
	if err := store.SaveSwimmer(ctx, tenantA, sw2, mv2, ev(tenantA, swim.ObjectSwimmer)); err != nil {
		t.Fatalf("move up: %v", err)
	}
	marks, err := store.Marks(ctx, tenantA, child)
	if err != nil || len(marks) != 1 || marks[0].Mark != swim.MarkAchieved {
		t.Fatalf("marks %v %+v", err, marks)
	}
	moves, err := store.Moves(ctx, tenantA, child)
	if err != nil || len(moves) != 2 || moves[0].FromLevel != "" || moves[1].FromLevel != l1 {
		t.Fatalf("moves %v %+v", err, moves)
	}
	if all, err := store.Swimmers(ctx, tenantA); err != nil || len(all) != 1 {
		t.Fatalf("swimmers %v %+v", err, all)
	}
	list, err := store.ByGuardian(ctx, tenantA, parent)
	if err != nil || len(list) != 1 || list[0].LevelID != l2 {
		t.Fatalf("by guardian %v %+v", err, list)
	}
	// Row level security: tenant B sees none of it.
	if _, err := store.Swimmer(ctx, tenantB, child); !errors.Is(err, swim.ErrNotFound) {
		t.Fatalf("tenant B saw a swimmer: %v", err)
	}
	if list, _ := store.ByGuardian(ctx, tenantB, parent); len(list) != 0 {
		t.Fatalf("tenant B saw swimmers %+v", list)
	}
	// The app may not delete a mark.
	if err := tenancy.WithTenant(ctx, app, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM swim_marks WHERE tenant_id = $1`, tenantA)
		return err
	}); err == nil {
		t.Fatal("the app deleted a mark")
	}
}
