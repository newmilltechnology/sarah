package notify

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/switches"
)

// sample is a neutral reminder of the kind a scheduling module registers.
func sample() Template {
	return Template{
		ID: "scheduling.reminder",
		Vars: []Var{
			{Name: "sender_name", Class: phiguard.P0},
			{Name: "date", Class: phiguard.P1},
			{Name: "time", Class: phiguard.P1},
			{Name: "staff_name", Class: phiguard.P1, LowerOnly: true},
		},
		Texts: []Text{
			{Channel: ChannelEmail, Level: switches.Full, Subject: "Appointment reminder",
				Body: "A reminder from {{sender_name}} of your appointment on {{date}} at {{time}}."},
			{Channel: ChannelEmail, Level: switches.Lower, Subject: "Appointment reminder",
				Body: "A reminder from {{sender_name}} of your appointment with {{staff_name}} on {{date}} at {{time}}."},
			{Channel: ChannelSMS, Level: switches.Full, Body: "{{sender_name}}: appointment {{date}} at {{time}}."},
		},
	}
}

func vars() map[string]string {
	return map[string]string{"sender_name": "SYNTH Office", "date": "Tue 24 Nov", "time": "9:00 am"}
}

func newReg(t *testing.T, ts ...Template) *Registry {
	t.Helper()
	r := NewRegistry()
	if err := r.Register(ts...); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return r
}

func TestRegistryFillFullAndLower(t *testing.T) {
	r := newReg(t, sample())
	got, err := r.Fill("scheduling.reminder", ChannelEmail, switches.Full, vars())
	if err != nil || got.Body != "A reminder from SYNTH Office of your appointment on Tue 24 Nov at 9:00 am." || got.Subject != "Appointment reminder" {
		t.Fatalf("Full = %q, %v", got.Body, err)
	}
	v := vars()
	v["staff_name"] = "Synth Staff"
	got, err = r.Fill("scheduling.reminder", ChannelEmail, switches.Lower, v)
	if err != nil || !strings.Contains(got.Body, "with Synth Staff") {
		t.Fatalf("Lower = %q, %v", got.Body, err)
	}
	// A LowerOnly value given at Full is dropped, never shown.
	got, err = r.Fill("scheduling.reminder", ChannelEmail, switches.Full, v)
	if err != nil || strings.Contains(got.Body, "Synth Staff") {
		t.Fatalf("Full with staff_name = %q, %v", got.Body, err)
	}
}

func TestRegistryLowerFallsBackToFull(t *testing.T) {
	r := newReg(t, sample())
	// Lower without the LowerOnly value: the Full text.
	got, err := r.Fill("scheduling.reminder", ChannelEmail, switches.Lower, vars())
	if err != nil || strings.Contains(got.Body, " with ") {
		t.Fatalf("Lower without staff_name = %q, %v", got.Body, err)
	}
	// SMS has no Lower text: the Full one, and the LowerOnly value dropped.
	v := vars()
	v["staff_name"] = "Synth Staff"
	got, err = r.Fill("scheduling.reminder", ChannelSMS, switches.Lower, v)
	if err != nil || got.Body != "SYNTH Office: appointment Tue 24 Nov at 9:00 am." || got.Subject != "" {
		t.Fatalf("SMS Lower = %q, %v", got.Body, err)
	}
}

func TestRegistryFillRefusals(t *testing.T) {
	r := newReg(t, sample())
	extra := vars()
	extra["note"] = "x"
	missing := vars()
	delete(missing, "time")
	empty := vars()
	empty["date"] = ""
	long := vars()
	long["date"] = strings.Repeat("d", 65)
	brace := vars()
	brace["date"] = "{{time}}"
	ctrl := vars()
	ctrl["date"] = "a\nb"
	cases := []struct {
		name  string
		id    TemplateID
		c     Channel
		level switches.Level
		vars  map[string]string
		want  error
	}{
		{"unknown id", "scheduling.none", ChannelEmail, switches.Full, vars(), ErrUnknownTemplate},
		{"bad level", "scheduling.reminder", ChannelEmail, switches.Level(9), vars(), ErrUnknownTemplate},
		{"unknown channel", "scheduling.reminder", Channel("fax"), switches.Full, vars(), ErrUnknownTemplate},
		{"extra key", "scheduling.reminder", ChannelEmail, switches.Full, extra, ErrVarNotAllowed},
		{"missing", "scheduling.reminder", ChannelEmail, switches.Full, missing, ErrMissingVar},
		{"empty", "scheduling.reminder", ChannelEmail, switches.Full, empty, ErrMissingVar},
		{"long", "scheduling.reminder", ChannelEmail, switches.Full, long, ErrBadValue},
		{"braces", "scheduling.reminder", ChannelEmail, switches.Full, brace, ErrBadValue},
		{"control", "scheduling.reminder", ChannelEmail, switches.Full, ctrl, ErrBadValue},
	}
	for _, tc := range cases {
		_, err := r.Fill(tc.id, tc.c, tc.level, tc.vars)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
}

func TestRegistrySMSTooLongAfterFill(t *testing.T) {
	r := newReg(t, Template{ID: "test.long", Vars: []Var{{Name: "a", Class: phiguard.P0}},
		Texts: []Text{{Channel: ChannelSMS, Level: switches.Full, Body: strings.Repeat("x", 300) + "{{a}}"}}})
	_, err := r.Fill("test.long", ChannelSMS, switches.Full, map[string]string{"a": strings.Repeat("y", 30)})
	if !errors.Is(err, ErrTooLong) {
		t.Fatalf("err = %v, want ErrTooLong", err)
	}
}

func TestRegisterRefusesBadTemplates(t *testing.T) {
	mut := func(f func(*Template)) Template { t := sample(); f(&t); return t }
	cases := map[string]Template{
		"bad id":           mut(func(t *Template) { t.ID = "Reminder" }),
		"id no module":     mut(func(t *Template) { t.ID = "reminder" }),
		"no texts":         mut(func(t *Template) { t.Texts = nil }),
		"P2 var":           mut(func(t *Template) { t.Vars[1].Class = phiguard.P2 }),
		"P3 var":           mut(func(t *Template) { t.Vars[1].Class = phiguard.P3 }),
		"bad var name":     mut(func(t *Template) { t.Vars[0].Name = "Sender" }),
		"dup var":          mut(func(t *Template) { t.Vars = append(t.Vars, Var{Name: "date", Class: phiguard.P1}) }),
		"unused var":       mut(func(t *Template) { t.Vars = append(t.Vars, Var{Name: "spare", Class: phiguard.P0}) }),
		"undeclared":       mut(func(t *Template) { t.Texts[0].Body += " {{reason}}" }),
		"lower-only full":  mut(func(t *Template) { t.Texts[0].Body += " {{staff_name}}" }),
		"lower no full":    mut(func(t *Template) { t.Texts[2].Level = switches.Lower }),
		"dup text":         mut(func(t *Template) { t.Texts = append(t.Texts, t.Texts[2]) }),
		"bad channel":      mut(func(t *Template) { t.Texts[2].Channel = "fax" }),
		"bad level":        mut(func(t *Template) { t.Texts[2].Level = switches.Level(7) }),
		"email no subject": mut(func(t *Template) { t.Texts[0].Subject = "" }),
		"subject newline":  mut(func(t *Template) { t.Texts[0].Subject = "a\nb" }),
		"sms subject":      mut(func(t *Template) { t.Texts[2].Subject = "x" }),
		"sms too long":     mut(func(t *Template) { t.Texts[2].Body = strings.Repeat("x", 321) }),
		"empty body":       mut(func(t *Template) { t.Texts[2].Body = "" }),
		"unclosed brace":   mut(func(t *Template) { t.Texts[2].Body = "{{sender_name}} {{date}} {{time}} {{" }),
		"stray close":      mut(func(t *Template) { t.Texts[2].Body = "{{sender_name}} }} {{date}} {{time}}" }),
		"nested":           mut(func(t *Template) { t.Texts[2].Body = "{{sender_{{date}}}} {{time}}" }),
		"bad utf8":         mut(func(t *Template) { t.Texts[2].Body = "{{sender_name}} {{date}} {{time}} \xff" }),
	}
	for name, tc := range cases {
		if err := NewRegistry().Register(tc); !errors.Is(err, ErrBadTemplate) {
			t.Errorf("%s: err = %v, want ErrBadTemplate", name, err)
		}
	}
}

func TestRegisterAllOrNothingDupAndFreeze(t *testing.T) {
	r := NewRegistry()
	bad := sample()
	bad.ID = "property.notice"
	bad.Vars[1].Class = phiguard.P2
	if err := r.Register(sample(), bad); !errors.Is(err, ErrBadTemplate) {
		t.Fatal("a bad template must refuse the whole call")
	}
	if r.Has("scheduling.reminder", ChannelEmail) {
		t.Fatal("nothing may be added from a refused call")
	}
	if err := r.Register(sample(), sample()); !errors.Is(err, ErrBadTemplate) {
		t.Fatal("a repeated id in one call must be refused")
	}
	if err := r.Register(sample()); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(sample()); !errors.Is(err, ErrBadTemplate) {
		t.Fatal("an id already registered must be refused")
	}
	if !r.Has("scheduling.reminder", ChannelSMS) || r.Has("scheduling.reminder", Channel("fax")) || r.Has("x.y", ChannelSMS) {
		t.Fatal("Has wrong")
	}
	r.Freeze()
	other := sample()
	other.ID = "property.rent_due"
	if err := r.Register(other); !errors.Is(err, ErrBadTemplate) {
		t.Fatal("Register after Freeze must fail")
	}
	if _, err := r.Fill("scheduling.reminder", ChannelEmail, switches.Full, vars()); err != nil {
		t.Fatalf("Fill after Freeze: %v", err)
	}
}

func TestRegistryErrorsCarryNoDetail(t *testing.T) {
	r := newReg(t, sample())
	v := vars()
	v["date"] = strings.Repeat("SECRET", 20)
	_, err := r.Fill("scheduling.reminder", ChannelEmail, switches.Full, v)
	if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "date") {
		t.Fatalf("error text %q leaks detail", err)
	}
	if txt := fmt.Sprint(ErrBadTemplate); strings.Contains(txt, "template") || strings.Contains(txt, "scheduling") {
		t.Fatalf("ErrBadTemplate text %q", txt)
	}
}

func TestRegistryConcurrentFill(t *testing.T) {
	r := newReg(t, sample())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := r.Fill("scheduling.reminder", ChannelSMS, switches.Full, vars()); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); r.Freeze() }()
	wg.Wait()
}

var _ Templates = (*Registry)(nil)
