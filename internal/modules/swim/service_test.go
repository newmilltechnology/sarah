package swim

import (
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

type fixture struct {
	svc           *Service
	store         *MemoryStore
	admin, desk   authz.Actor
	other         authz.Actor
	clock         time.Time
	hidden        map[string]bool
	tenant        string
	child, child2 string
	parent        string
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: NewMemoryStore(), clock: time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC), hidden: map[string]bool{}}
	f.tenant = newID(t)
	f.admin = authz.Actor{TenantID: f.tenant, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	f.desk = authz.Actor{TenantID: f.tenant, UserID: newID(t), Role: authz.RoleFrontDesk, MFAVerified: true}
	f.other = authz.Actor{TenantID: f.tenant, UserID: newID(t), Role: authz.RoleClinician, MFAVerified: true}
	f.child, f.child2, f.parent = newID(t), newID(t), newID(t)
	svc, err := New(Deps{Store: f.store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		Customers: func(_ context.Context, _ authz.Actor, id string) error {
			if f.hidden[id] {
				return errors.New("not visible")
			}
			return nil
		},
		Now: func() time.Time { f.clock = f.clock.Add(time.Minute); return f.clock }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

// programme saves SYNTH levels: Starfish (2 skills), Turtle (1), Shark (0).
func (f *fixture) programme(t *testing.T) Programme {
	t.Helper()
	p, err := f.svc.SaveProgramme(context.Background(), f.admin, 0, []Level{
		{Name: "SYNTH Starfish", Ratio: 4, Skills: []Skill{{Name: "SYNTH Float on back 5 s"}, {Name: "SYNTH Blow bubbles"}}},
		{Name: "SYNTH Turtle", Ratio: 6, Skills: []Skill{{Name: "SYNTH Front glide"}}},
		{Name: "SYNTH Shark", Ratio: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProgrammeRules(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.svc.SaveProgramme(ctx, f.desk, 0, nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("front desk saved the programme: %v", err)
	}
	p := f.programme(t)
	if p.Version != 1 || len(p.Levels) != 3 || len(p.Levels[0].Skills) != 2 || !p.Levels[0].Active {
		t.Fatalf("programme %+v", p)
	}
	if _, err := f.svc.SaveProgramme(ctx, f.admin, 0, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	// A level and a skill left out are kept, inactive.
	l0 := p.Levels[0]
	p2, err := f.svc.SaveProgramme(ctx, f.admin, 1, []Level{
		{ID: l0.ID, Name: "SYNTH Starfish", Ratio: 4, Skills: []Skill{l0.Skills[1]}},
		{ID: p.Levels[2].ID, Name: "SYNTH Shark", Ratio: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Levels) != 3 || p2.Levels[2].ID != p.Levels[1].ID || p2.Levels[2].Active {
		t.Fatalf("retired level not kept: %+v", p2.Levels)
	}
	if len(p2.Levels[0].Skills) != 2 || p2.Levels[0].Skills[1].ID != l0.Skills[0].ID || p2.Levels[0].Skills[1].Active {
		t.Fatalf("retired skill not kept: %+v", p2.Levels[0].Skills)
	}
	// A skill may not move to another level; an unknown id is refused.
	if _, err := f.svc.SaveProgramme(ctx, f.admin, 2, []Level{{ID: p.Levels[2].ID, Name: "SYNTH Shark",
		Skills: []Skill{l0.Skills[1]}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("skill moved level: %v", err)
	}
	if _, err := f.svc.SaveProgramme(ctx, f.admin, 2, []Level{{ID: newID(t), Name: "SYNTH X"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown level id: %v", err)
	}
	if _, err := f.svc.SaveProgramme(ctx, f.admin, 2, []Level{{Name: " "}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank name: %v", err)
	}
	if _, err := f.svc.SaveProgramme(ctx, f.admin, 2, []Level{{Name: "SYNTH X", Ratio: MaxRatio + 1}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ratio: %v", err)
	}
	if _, err := f.svc.Programme(ctx, f.other); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician read the programme: %v", err)
	}
}

func TestSwimmerMarksAndMoveUp(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := f.programme(t)
	starfish, turtle, shark := p.Levels[0], p.Levels[1], p.Levels[2]

	sw, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child, LevelID: starfish.ID, Guardians: []string{f.parent, f.parent}})
	if err != nil {
		t.Fatal(err)
	}
	if sw.Version != 1 || len(sw.Guardians) != 1 {
		t.Fatalf("swimmer %+v", sw)
	}
	// Re-enrolling over an existing swimmer is a conflict.
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child, LevelID: starfish.ID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("enrolled twice: %v", err)
	}
	// A guardian may not be the swimmer; a hidden customer is not found.
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child2, LevelID: starfish.ID, Guardians: []string{f.child2}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("own guardian: %v", err)
	}
	f.hidden[f.child2] = true
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child2, LevelID: starfish.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden customer: %v", err)
	}
	// The front desk may not re-place a swimmer; an admin may.
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child, LevelID: turtle.ID, Version: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("desk placed: %v", err)
	}

	if _, err := f.svc.MoveUp(ctx, f.desk, f.child, 1); !errors.Is(err, ErrNotReady) {
		t.Fatalf("moved up with no marks: %v", err)
	}
	if _, err := f.svc.AddMark(ctx, f.desk, f.child, MarkInput{SkillID: turtle.Skills[0].ID, Mark: MarkAchieved}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("marked another level's skill: %v", err)
	}
	if _, err := f.svc.AddMark(ctx, f.desk, f.child, MarkInput{SkillID: starfish.Skills[0].ID, Mark: "great"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad mark: %v", err)
	}
	for _, in := range []MarkInput{{starfish.Skills[0].ID, MarkWorking}, {starfish.Skills[0].ID, MarkAchieved}, {starfish.Skills[1].ID, MarkAchieved}} {
		if _, err := f.svc.AddMark(ctx, f.desk, f.child, in); err != nil {
			t.Fatal(err)
		}
	}
	pr, err := f.svc.Progress(ctx, f.desk, f.child)
	if err != nil {
		t.Fatal(err)
	}
	if !pr.Ready || pr.LevelName != "SYNTH Starfish" || pr.NextLevel != "SYNTH Turtle" || len(pr.Skills) != 2 || pr.Skills[0].Mark != MarkAchieved {
		t.Fatalf("progress %+v", pr)
	}
	if _, err := f.svc.MoveUp(ctx, f.desk, f.child, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale move: %v", err)
	}
	sw, err = f.svc.MoveUp(ctx, f.desk, f.child, 1)
	if err != nil {
		t.Fatal(err)
	}
	if sw.LevelID != turtle.ID || sw.Version != 2 {
		t.Fatalf("after move %+v", sw)
	}
	pr, _ = f.svc.Progress(ctx, f.desk, f.child)
	if pr.Ready || len(pr.Skills) != 1 || pr.Skills[0].Mark != "" || len(pr.Moves) != 2 || pr.Moves[1].Kind != MoveUp {
		t.Fatalf("progress at the new level %+v", pr)
	}
	// Shark has no skills: a swimmer there is never ready, and the top
	// level has nowhere to go.
	if _, err := f.svc.SaveSwimmer(ctx, f.admin, SwimmerInput{CustomerID: f.child, LevelID: shark.ID, Guardians: []string{f.parent}, Version: 2}); err != nil {
		t.Fatal(err)
	}
	pr, _ = f.svc.Progress(ctx, f.desk, f.child)
	if pr.Ready || pr.NextLevel != "" || pr.Moves[2].Kind != MovePlaced || pr.Moves[2].FromLevel != turtle.ID {
		t.Fatalf("top level %+v", pr)
	}
	if _, err := f.svc.MoveUp(ctx, f.desk, f.child, 3); !errors.Is(err, ErrNotReady) {
		t.Fatalf("moved past the top: %v", err)
	}
	f.hidden[f.child2] = true
	if list, err := f.svc.Swimmers(ctx, f.desk); err != nil || len(list) != 1 || list[0].CustomerID != f.child {
		t.Fatalf("swimmers %v %+v", err, list)
	}
	if _, err := f.svc.Swimmers(ctx, f.other); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician listed swimmers: %v", err)
	}
	if _, err := f.svc.Progress(ctx, f.other, f.child); !errors.Is(err, ErrForbidden) {
		t.Fatalf("clinician read progress: %v", err)
	}
}

func TestGuardianReport(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := f.programme(t)
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child, LevelID: p.Levels[0].ID, Guardians: []string{f.parent}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child2, LevelID: p.Levels[1].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddMark(ctx, f.desk, f.child, MarkInput{SkillID: p.Levels[0].Skills[0].ID, Mark: MarkWorking}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.GuardianReport(ctx, f.tenant, f.parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Swimmer.CustomerID != f.child || got[0].Skills[0].Mark != MarkWorking {
		t.Fatalf("report %+v", got)
	}
	if got[0].Swimmer.UpdatedBy != "" || len(got[0].Swimmer.Guardians) != 0 || got[0].Moves[0].By != "" {
		t.Fatalf("report names staff or guardians: %+v", got[0])
	}
	none, err := f.svc.GuardianReport(ctx, f.tenant, newID(t))
	if err != nil || len(none) != 0 {
		t.Fatalf("a stranger's report: %v %+v", err, none)
	}
	if _, err := f.svc.GuardianReport(ctx, f.tenant, "nope"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad id: %v", err)
	}
}

func TestEveryWriteIsAudited(t *testing.T) {
	f := setup(t)
	p := f.programme(t)
	if _, err := f.svc.SaveSwimmer(context.Background(), f.desk, SwimmerInput{CustomerID: f.child, LevelID: p.Levels[0].ID}); err != nil {
		t.Fatal(err)
	}
	if len(f.store.Events) != 2 || f.store.Events[0].Action != ObjectProgramme+ActSave || f.store.Events[1].Action != ObjectSwimmer+ActPlace {
		t.Fatalf("events %+v", f.store.Events)
	}
}

// The classes module's checks: a guardian acts for their swimmer (and a
// customer for themself), a stranger does not; a swimmer is eligible only
// at their own level.
func TestActsForAndEligible(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := f.programme(t)
	if _, err := f.svc.SaveSwimmer(ctx, f.desk, SwimmerInput{CustomerID: f.child, LevelID: p.Levels[0].ID, Guardians: []string{f.parent}}); err != nil {
		t.Fatal(err)
	}
	if deps, err := f.svc.Dependents(ctx, f.tenant, f.parent); err != nil || len(deps) != 1 || deps[0] != f.child {
		t.Fatalf("dependents = %v, %v", deps, err)
	}
	if f.svc.ActsFor(ctx, f.tenant, f.parent, f.child) != nil || f.svc.ActsFor(ctx, f.tenant, f.child, f.child) != nil {
		t.Fatal("a guardian or the swimmer refused")
	}
	if f.svc.ActsFor(ctx, f.tenant, newID(t), f.child) == nil || f.svc.ActsFor(ctx, f.tenant, f.parent, f.child2) == nil {
		t.Fatal("a stranger, or a guardian of nobody there, allowed")
	}
	if f.svc.Eligible(ctx, f.tenant, f.child, p.Levels[0].ID) != nil {
		t.Fatal("swimmer refused at their own level")
	}
	if f.svc.Eligible(ctx, f.tenant, f.child, p.Levels[1].ID) == nil || f.svc.Eligible(ctx, f.tenant, f.child2, p.Levels[0].ID) == nil {
		t.Fatal("eligible at another level, or not a swimmer")
	}
}
