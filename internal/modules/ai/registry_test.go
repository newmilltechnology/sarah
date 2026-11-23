package ai

import (
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/phiguard"
)

func TestAddAcceptsEachOutput(t *testing.T) {
	r := NewRegistry()
	for _, a := range []Action{textAction(), choiceAction(), fieldsAction()} {
		if err := r.Add(a); err != nil {
			t.Errorf("%s: %v", a.ID, err)
		}
	}
}

// Every refusal Add makes, one at a time from a good action.
func TestAddRefusals(t *testing.T) {
	cases := map[string]func(a *Action){
		"malformed id":           func(a *Action) { a.ID = "Synthmod.summary" },
		"id with no name":        func(a *Action) { a.ID = "synthmod." },
		"id with no module":      func(a *Action) { a.ID = "summary" },
		"module mismatch":        func(a *Action) { a.Module = "othermod" },
		"long id":                func(a *Action) { a.ID = "synthmod." + strings.Repeat("a", 70) },
		"no title":               func(a *Action) { a.Title = "" },
		"no input":               func(a *Action) { a.Input = nil },
		"no roles":               func(a *Action) { a.Roles = nil },
		"unknown role":           func(a *Action) { a.Roles = []authz.Role{"superuser"} },
		"unregistered field":     func(a *Action) { a.Fields = []string{"ai_test.never_registered"} },
		"no fields":              func(a *Action) { a.Fields = nil },
		"duplicate field":        func(a *Action) { a.Fields = []string{fNote, fNote} },
		"field above max class":  func(a *Action) { a.MaxClass = phiguard.P0 },
		"P2 field":               func(a *Action) { a.Fields = []string{fDiag} },
		"max class P2":           func(a *Action) { a.MaxClass, a.Fields = phiguard.P2, []string{fDiag} },
		"max class P3":           func(a *Action) { a.MaxClass, a.Fields = phiguard.P3, []string{fPsy} },
		"max class P2, P1 field": func(a *Action) { a.MaxClass = phiguard.P2 },
		"negative class":         func(a *Action) { a.MaxClass = -1 },
		"empty instructions":     func(a *Action) { a.Instructions = "" },
		"long instructions":      func(a *Action) { a.Instructions = strings.Repeat("x", MaxInstructions+1) },
		"bad utf8 instructions":  func(a *Action) { a.Instructions = "SYNTH \xff" },
		"no input cap":           func(a *Action) { a.MaxInputChars = 0 },
		"huge input cap":         func(a *Action) { a.MaxInputChars = MaxInputCeiling + 1 },
		"unknown output":         func(a *Action) { a.Output = "html" },
		"no output":              func(a *Action) { a.Output = "" },
		"text without cap":       func(a *Action) { a.MaxChars = 0 },
		"text over cap":          func(a *Action) { a.MaxChars = MaxOutputChars + 1 },
		"text with choices":      func(a *Action) { a.Choices = []string{"a", "b"} },
		"text with fields":       func(a *Action) { a.OutFields = []Field{{Key: "a", MaxChars: 5}} },
	}
	for name, mut := range cases {
		a := textAction()
		mut(&a)
		if err := NewRegistry().Add(a); !errors.Is(err, ErrBadAction) {
			t.Errorf("%s: %v", name, err)
		}
	}
	choice := map[string]func(a *Action){
		"one choice":       func(a *Action) { a.Choices = []string{"only"} },
		"empty choice":     func(a *Action) { a.Choices = []string{"a", ""} },
		"duplicate choice": func(a *Action) { a.Choices = []string{"a", "a"} },
		"long choice":      func(a *Action) { a.Choices = []string{"a", strings.Repeat("b", MaxChoiceChars+1)} },
		"too many choices": func(a *Action) { a.Choices = make([]string, MaxChoices+1) },
		"choice with cap":  func(a *Action) { a.MaxChars = 10 },
		"choice w/ fields": func(a *Action) { a.OutFields = []Field{{Key: "a", MaxChars: 5}} },
	}
	for name, mut := range choice {
		a := choiceAction()
		mut(&a)
		if err := NewRegistry().Add(a); !errors.Is(err, ErrBadAction) {
			t.Errorf("%s: %v", name, err)
		}
	}
	fields := map[string]func(a *Action){
		"no out fields":     func(a *Action) { a.OutFields = nil },
		"bad key":           func(a *Action) { a.OutFields = []Field{{Key: "Goal", MaxChars: 5}} },
		"duplicate key":     func(a *Action) { a.OutFields = []Field{{Key: "a", MaxChars: 5}, {Key: "a", MaxChars: 5}} },
		"field with no cap": func(a *Action) { a.OutFields = []Field{{Key: "a"}} },
		"field over cap":    func(a *Action) { a.OutFields = []Field{{Key: "a", MaxChars: MaxOutputChars + 1}} },
		"too many fields":   func(a *Action) { a.OutFields = make([]Field, MaxOutFields+1) },
		"fields w/ choices": func(a *Action) { a.Choices = []string{"a", "b"} },
		"fields with cap":   func(a *Action) { a.MaxChars = 10 },
	}
	for name, mut := range fields {
		a := fieldsAction()
		mut(&a)
		if err := NewRegistry().Add(a); !errors.Is(err, ErrBadAction) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAddRefusesDuplicateAndClosed(t *testing.T) {
	r := NewRegistry()
	if err := r.Add(textAction()); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(textAction()); !errors.Is(err, ErrBadAction) {
		t.Fatalf("duplicate: %v", err)
	}
	r.Close()
	if err := r.Add(choiceAction()); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed: %v", err)
	}
}

// Add copies its slices: changing the caller's afterwards changes nothing.
func TestAddCopies(t *testing.T) {
	r := NewRegistry()
	a := choiceAction()
	if err := r.Add(a); err != nil {
		t.Fatal(err)
	}
	a.Choices[0] = "SYNTH changed"
	a.Roles[0] = authz.RoleAdmin
	got, _ := r.get(a.ID)
	if got.Choices[0] != "calm" || got.Roles[0] != authz.RoleClinician {
		t.Fatal("registry shares the caller's slices")
	}
}
