package schedapi

import (
	"errors"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/access"
)

const (
	synthTenant = "00000000-0000-4000-8000-0000000000a1"
	synthOther  = "00000000-0000-4000-8000-0000000000a2"
	synthStaff  = "00000000-0000-4000-8000-0000000000b1"
)

func TestWordsNeutralUntilSetOnce(t *testing.T) {
	l := NewLayer()
	if l.Words() != NeutralWords() {
		t.Fatalf("new layer words = %+v, want neutral", l.Words())
	}
	if err := l.SetWords(Words{Staff: "SYNTH"}); !errors.Is(err, ErrLayer) {
		t.Fatalf("incomplete words: err = %v, want ErrLayer", err)
	}
	w := Words{Staff: "SYNTH one", StaffPlural: "SYNTH many", Customer: "SYNTH c", CustomerPlural: "SYNTH cs",
		BookableType: "SYNTH type", Appointment: "SYNTH appt"}
	if err := l.SetWords(w); err != nil {
		t.Fatalf("SetWords: %v", err)
	}
	if err := l.SetWords(w); !errors.Is(err, ErrLayer) {
		t.Fatalf("second SetWords: err = %v, want ErrLayer", err)
	}
	if l.Words() != w {
		t.Fatalf("words = %+v, want %+v", l.Words(), w)
	}
	var nilLayer *Layer
	if nilLayer.Words() != NeutralWords() || nilLayer.Links(scheduling.Appointment{}) != nil {
		t.Fatal("a nil layer must read as neutral with no links")
	}
}

func TestLinksInOrderAndOncePerKind(t *testing.T) {
	l := NewLayer()
	always := func(href string) LinkFunc {
		return func(scheduling.Appointment) (Link, bool) {
			return Link{Kind: "ignored", Label: "SYNTH", Href: href}, true
		}
	}
	if err := l.RegisterLink("a", always("/a")); err != nil {
		t.Fatal(err)
	}
	if err := l.RegisterLink("b", func(scheduling.Appointment) (Link, bool) { return Link{}, false }); err != nil {
		t.Fatal(err)
	}
	if err := l.RegisterLink("c", always("/c")); err != nil {
		t.Fatal(err)
	}
	if err := l.RegisterLink("a", always("/x")); !errors.Is(err, ErrLayer) {
		t.Fatalf("repeated kind: err = %v, want ErrLayer", err)
	}
	if err := l.RegisterLink("", always("/x")); !errors.Is(err, ErrLayer) {
		t.Fatalf("empty kind: err = %v, want ErrLayer", err)
	}
	got := l.Links(scheduling.Appointment{})
	if len(got) != 2 || got[0].Kind != "a" || got[0].Href != "/a" || got[1].Kind != "c" {
		t.Fatalf("links = %+v", got)
	}
}

func TestAllowsOnlySameTenantEnabledActors(t *testing.T) {
	l := NewLayer()
	if l.Allows(authz.Actor{TenantID: synthTenant}, access.View, scheduling.Appointment{TenantID: synthTenant}) {
		t.Fatal("no rule must allow nothing")
	}
	if err := l.RegisterAccessRule(func(authz.Actor, access.Action, scheduling.Appointment) bool { return true }); err != nil {
		t.Fatal(err)
	}
	appt := scheduling.Appointment{TenantID: synthTenant}
	for name, a := range map[string]authz.Actor{
		"other tenant": {TenantID: synthOther, UserID: synthStaff},
		"no tenant":    {UserID: synthStaff},
		"disabled":     {TenantID: synthTenant, UserID: synthStaff, Disabled: true},
	} {
		if l.Allows(a, access.View, appt) {
			t.Errorf("%s: allowed", name)
		}
	}
	if !l.Allows(authz.Actor{TenantID: synthTenant, UserID: synthStaff}, access.View, appt) {
		t.Fatal("same-tenant actor refused by an allow-all rule")
	}
}

func TestFreezeEndsRegistration(t *testing.T) {
	l := NewLayer()
	l.Freeze()
	l.Freeze()
	if err := l.SetWords(NeutralWords()); !errors.Is(err, ErrFrozen) {
		t.Errorf("SetWords after Freeze: %v", err)
	}
	if err := l.RegisterLink("a", func(scheduling.Appointment) (Link, bool) { return Link{}, false }); !errors.Is(err, ErrFrozen) {
		t.Errorf("RegisterLink after Freeze: %v", err)
	}
	if err := l.RegisterAccessRule(func(authz.Actor, access.Action, scheduling.Appointment) bool { return true }); !errors.Is(err, ErrFrozen) {
		t.Errorf("RegisterAccessRule after Freeze: %v", err)
	}
}
