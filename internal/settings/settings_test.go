package settings

import (
	"context"
	"errors"
	"testing"
	"time"
)

const clinic = "8a8a8a8a-0000-4000-8000-000000000001"

func defs() []Def {
	return []Def{
		{Key: "notes.cosign_required", Label: "Co-sign", Kind: Bool, Default: "false"},
		{Key: "notes.style", Label: "Style", Kind: Choice, Default: "soap", Choices: []string{"soap", "dap"}},
		{Key: "reminders.hours_before", Label: "Hours", Kind: Int, Default: "24", Min: 1, Max: 72},
		{Key: "portal.welcome", Label: "Welcome", Kind: Text, Default: ""},
	}
}

func TestRegisterRefusesBadDefs(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(defs()...); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]Def{
		"repeat":      {Key: "notes.style", Label: "x", Kind: Bool, Default: "true"},
		"bad key":     {Key: "Notes.Style", Label: "x", Kind: Bool, Default: "true"},
		"no module":   {Key: "style", Label: "x", Kind: Bool, Default: "true"},
		"bad default": {Key: "notes.x", Label: "x", Kind: Int, Default: "99", Min: 1, Max: 2},
		"no label":    {Key: "notes.y", Kind: Bool, Default: "true"},
	} {
		if err := r.Register(d); !errors.Is(err, ErrBadDef) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestGetSetAndLocks(t *testing.T) {
	ctx := context.Background()
	r := NewRegistry()
	_ = r.Register(defs()...)
	s := &Settings{Registry: r, Store: NewMemoryStore(), Locks: ParseLocks(" reminders.* , portal.welcome ")}
	if v, _ := s.Get(ctx, clinic, "notes.style"); v != "soap" {
		t.Fatalf("default = %q", v)
	}
	at := time.Now()
	if err := s.Set(ctx, clinic, "notes.style", "dap", "", at); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get(ctx, clinic, "notes.style"); v != "dap" {
		t.Fatalf("after Set = %q", v)
	}
	for key, val := range map[string]string{"notes.style": "free", "notes.cosign_required": "yes"} {
		if err := s.Set(ctx, clinic, key, val, "", at); !errors.Is(err, ErrInvalid) {
			t.Errorf("Set %s=%s = %v", key, val, err)
		}
	}
	if err := s.Set(ctx, clinic, "reminders.hours_before", "12", "", at); !errors.Is(err, ErrLocked) {
		t.Errorf("locked module = %v", err)
	}
	if err := s.Set(ctx, clinic, "portal.welcome", "hi", "", at); !errors.Is(err, ErrLocked) {
		t.Errorf("locked key = %v", err)
	}
	if err := s.Set(ctx, clinic, "nobody.knows", "x", "", at); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown = %v", err)
	}
	if b, _ := s.Bool(ctx, clinic, "notes.cosign_required"); b {
		t.Error("Bool default wrong")
	}
	rows, _ := s.Rows(ctx, clinic)
	if len(rows) != 4 || rows[0].Key != "notes.cosign_required" || !rows[2].Locked && rows[2].Key == "portal.welcome" {
		t.Fatalf("rows = %+v", rows)
	}
	if !(Locks{"all"}).Locked("x.y") || (Locks{"notes.*"}).Locked("note.x") {
		t.Error("lock matching wrong")
	}
	if v, err := (Def{Kind: Int, Min: 1, Max: 5}).Check(" 03 "); err != nil || v != "3" {
		t.Errorf("int clean = %q, %v", v, err)
	}
}

func TestZoneKindAndCoreTimeZone(t *testing.T) {
	d := CoreDefs()[0]
	for v, ok := range map[string]bool{"": true, "America/Chicago": true, "UTC": true, "Local": false, "SYNTH/Nowhere": false, "../etc": false} {
		if _, err := d.Check(v); (err == nil) != ok {
			t.Errorf("%q: %v", v, err)
		}
	}
	r := NewRegistry()
	if err := r.Register(CoreDefs()...); err != nil {
		t.Fatal(err)
	}
	s := &Settings{Registry: r, Store: NewMemoryStore()}
	ctx := context.Background()
	if loc, err := s.Location(ctx, "SYNTH-tenant"); err != nil || loc != time.Local {
		t.Fatalf("default = %v, %v", loc, err)
	}
	if err := s.Set(ctx, "SYNTH-tenant", CoreTimeZone, "America/Chicago", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if loc, err := s.Location(ctx, "SYNTH-tenant"); err != nil || loc.String() != "America/Chicago" {
		t.Fatalf("set = %v, %v", loc, err)
	}
}
