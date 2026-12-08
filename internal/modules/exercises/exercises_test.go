package exercises

import (
	"context"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
	"newmill-platform/internal/recordkit/kittest"
)

const clin = authz.RoleClinician

func TestSpecValid(t *testing.T) {
	if err := Spec().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestProgramsAndReviews(t *testing.T) {
	k := kittest.New(t, Spec())
	client := k.Ref("customer")
	ex := k.Create(clin, "exercise", "", map[string]string{"name": "SYNTH wall slide", "region": "Shoulder", "how": "SYNTH steps", "reps": "10"})
	k.Refs[ExerciseRef+":"+ex.ID] = true // the documents registry knows the library exercise
	if err := k.Try(clin, "program", "", map[string]string{"client": client, "title": "SYNTH shoulder", "start": "2026-12-01", "review": "2026-11-30"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("review before start: %v", err)
	}
	p := k.Create(clin, "program", "", map[string]string{"client": client, "title": "SYNTH shoulder", "start": "2026-12-01", "review": "2026-12-10"})
	k.Create(clin, "program", "", map[string]string{"client": client, "title": "SYNTH later", "start": "2026-12-01", "review": "2027-01-30"})
	k.Create(clin, "step", p.ID, map[string]string{"exercise": ex.ID, "sets": "3", "reps": "10", "often": "twice a day"})
	if err := k.Try(clin, "step", p.ID, map[string]string{"exercise": k.ID()}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("step with an unknown exercise: %v", err)
	}
	k.Create(clin, "log", p.ID, map[string]string{"on": "2026-12-05", "done": "Some of it", "pain": "4"})
	if err := k.Try(clin, "log", p.ID, map[string]string{"on": "2026-12-09", "done": "All of it"}); !kittest.Is(err, recordkit.ErrInvalid) {
		t.Fatalf("report ahead of today: %v", err)
	}
	r := k.Report(clin, "reviews")
	if len(r.Rows) != 1 || r.Rows[0][0] != "2026-12-10" || r.Rows[0][4] != "Some of it" || r.Rows[0][5] != "4" {
		t.Fatalf("reviews %+v", r)
	}
	k.Move(clin, p, "completed")
	if err := k.Try(clin, "log", p.ID, map[string]string{"on": "2026-12-06", "done": "All of it"}); !kittest.Is(err, recordkit.ErrConflict) {
		t.Fatalf("report on a completed program: %v", err)
	}
	if _, err := k.Svc.List(context.Background(), k.As(authz.RoleFrontDesk), "program", recordkit.ListQuery{}); !kittest.Is(err, recordkit.ErrForbidden) {
		t.Fatalf("front desk read programs: %v", err)
	}
}
