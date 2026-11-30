package portal_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/portal"
	"newmill-platform/internal/modules/portal/portalfixtures"
)

// TestLinkAuditObject: every portal_link.* event about a known link carries
// the link's purpose key as its object type and the link's id as its
// object id: made, checked (right date, wrong date, lock, refused after),
// used and revoked. Before a link is known (an unknown token, a make the
// ref refuses) and on a list, the object type stays portal_link.
func TestLinkAuditObject(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	setVal(t, e.set, e.tenant, portal.SettingLockAfterTries, "3")

	// Used: the right date, then a write that works.
	usedTok, used := e.link()
	checked, err := e.svc.CheckBirthDate(ctx, e.tenant, usedTok, e.birth)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Complete(ctx, checked, func(pgx.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Check(ctx, e.tenant, usedTok); err != portal.ErrLinkRefused {
		t.Fatalf("used link: %v", err)
	}
	// Locked: three wrong dates.
	lockTok, locked := e.link()
	for i := 0; i < 3; i++ {
		if _, err := e.svc.CheckBirthDate(ctx, e.tenant, lockTok, e.birth.AddDate(0, 0, 1)); err != portal.ErrLinkRefused {
			t.Fatalf("wrong date %d: %v", i, err)
		}
	}
	// Revoked.
	_, revoked := e.link()
	if err := e.svc.RevokeLink(ctx, e.staff, revoked.ID); err != nil {
		t.Fatal(err)
	}
	// Not known yet.
	if _, err := e.svc.Check(ctx, e.tenant, "SYNTH-unknown-token"); err != portal.ErrLinkRefused {
		t.Fatalf("unknown token: %v", err)
	}
	if _, _, err := e.svc.MakeLinkFor(ctx, e.staff, e.purpose, e.client, portalfixtures.NewID(), 0); err != portal.ErrBadRequest {
		t.Fatalf("bad ref: %v", err)
	}
	if _, err := e.svc.Links(ctx, e.staff, e.client); err != nil {
		t.Fatal(err)
	}

	known := map[string]bool{used.ID: true, locked.ID: true, revoked.ID: true}
	seen := map[string]int{}
	var unknown, lists int
	for _, ev := range e.events(e.tenant) {
		if !strings.HasPrefix(ev.Action, "portal_link.") {
			continue
		}
		switch {
		case known[ev.ObjectID]:
			if ev.ObjectType != portalfixtures.SynthPurpose {
				t.Errorf("%s %s on a known link: object type %q", ev.Action, ev.Outcome, ev.ObjectType)
			}
			seen[ev.Action]++
		case ev.Action == portal.AuditLinkList:
			if ev.ObjectType != portal.ObjectLink || ev.ObjectID != "" {
				t.Errorf("list: %q %q", ev.ObjectType, ev.ObjectID)
			}
			lists++
		default:
			// The unknown token, and the make the ref refused (its id was
			// never a link).
			if ev.ObjectType != portal.ObjectLink {
				t.Errorf("%s %s before a link is known: object type %q", ev.Action, ev.Outcome, ev.ObjectType)
			}
			unknown++
		}
	}
	for _, a := range []string{portal.AuditLinkMade, portal.AuditLinkCheck, portal.AuditLinkLocked, portal.AuditLinkUsed, portal.AuditLinkRevoked} {
		if seen[a] == 0 {
			t.Errorf("no %s event on a known link", a)
		}
	}
	if seen[portal.AuditLinkMade] != 3 || unknown != 2 || lists != 1 {
		t.Fatalf("made %d, unknown %d, lists %d", seen[portal.AuditLinkMade], unknown, lists)
	}
}
