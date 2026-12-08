//go:build !assembly || a_swimschool

package seeddemo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/swim"
	"newmill-platform/internal/modules/swim/swimpg"
)

// swimProgramme is a sample learn-to-swim programme, lowest level first:
// a level's name, its ratio of swimmers per instructor, and its skills.
// Every name starts SYNTH: it is sample data for the owner to replace.
var swimProgramme = []struct {
	name   string
	ratio  int
	skills []string
}{
	{"SYNTH Parent and Tot", 8, []string{"SYNTH Enters the water with a parent", "SYNTH Blows bubbles", "SYNTH Kicks with support"}},
	{"SYNTH Starfish", 4, []string{"SYNTH Puts face in for 3 seconds", "SYNTH Floats on back with help", "SYNTH Glides on front with help"}},
	{"SYNTH Turtle", 4, []string{"SYNTH Floats on back for 5 seconds", "SYNTH Glides on front for 2 metres", "SYNTH Rolls from front to back"}},
	{"SYNTH Dolphin", 6, []string{"SYNTH Freestyle 5 metres, breathing to the side", "SYNTH Backstroke 5 metres", "SYNTH Treads water for 15 seconds"}},
	{"SYNTH Shark", 8, []string{"SYNTH Freestyle 15 metres", "SYNTH Backstroke 15 metres", "SYNTH Breaststroke kick 10 metres", "SYNTH Treads water for 1 minute"}},
}

// SwimSchool makes one synthetic swim school over pool (the swim school
// build's migrations already applied): its owner (the admin), an
// instructor at the front desk role, and a sample programme of five
// levels with their skills, saved through the swim service so it is
// audited as the owner saving it would be. It is not HIPAA-covered. It
// returns the school's id and the text of its logins, which holds
// passwords and TOTP secrets: write it only to a file the caller creates,
// never to a log.
func SwimSchool(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte) (string, string, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Swim School", false, []seat{
		{authz.RoleAdmin, "SYNTH Owner"}, {authz.RoleFrontDesk, "SYNTH Instructor"}})
	if err != nil {
		return "", "", err
	}
	relay := audit.NewRelay(pgstore.New(pool))
	svc, err := swim.New(swim.Deps{Store: swimpg.New(pool, true), Writer: audit.NewWriter(pgstore.New(pool)),
		// The seed makes no swimmers, so it never asks about a customer.
		Customers: func(context.Context, authz.Actor, string) error { return errors.New("no customers in the seed") },
		Now:       time.Now,
		Kick:      func(tenantID string) { _, _ = relay.Run(context.Background(), tenantID) }})
	if err != nil {
		return "", "", errors.New("swim service")
	}
	var levels []swim.Level
	for _, l := range swimProgramme {
		lv := swim.Level{Name: l.name, Ratio: l.ratio}
		for _, s := range l.skills {
			lv.Skills = append(lv.Skills, swim.Skill{Name: s})
		}
		levels = append(levels, lv)
	}
	owner := authz.Actor{TenantID: id, UserID: people[0].id, Role: authz.RoleAdmin, MFAVerified: true}
	if _, err := svc.SaveProgramme(ctx, owner, 0, levels); err != nil {
		return "", "", errors.New("sample programme")
	}
	if _, err := relay.Run(ctx, id); err != nil {
		return "", "", errors.New("audit relay")
	}
	chainOK, err := verifyChain(ctx, pool, id)
	if err != nil || !chainOK {
		return "", "", errors.New("audit chain check")
	}
	return id, credentialsText("swim school", id, people), nil
}
