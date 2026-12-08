package swim

import (
	"bytes"
	"context"
	"strings"
	"testing"

	sw "newmill-platform/internal/modules/swim"
)

type fakeReporter struct{ calls int }

func (f *fakeReporter) GuardianReport(context.Context, string, string) ([]sw.Progress, error) {
	f.calls++
	return nil, nil
}

// The page needs a portal, a service and names.
func TestAccountPagesNeedParts(t *testing.T) {
	name := func(context.Context, string, string) string { return "SYNTH" }
	if AccountPages(nil, &fakeReporter{}, name) == nil {
		t.Fatal("pages without a customer portal")
	}
}

// The swimmers page renders a guardian's swimmers, and an empty list says
// how to get linked.
func TestSwimmersPage(t *testing.T) {
	var b bytes.Buffer
	view := []swimmerView{{Name: "SYNTH Ava", Progress: sw.Progress{LevelName: "SYNTH Starfish", Ready: true, NextLevel: "SYNTH Seal",
		Skills: []sw.SkillProgress{{Name: "SYNTH Float", Mark: "secure"}}}}}
	if err := swimmersPage.Execute(&b, view); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SYNTH Ava", "SYNTH Starfish", "ready to move up to SYNTH Seal", "SYNTH Float", "secure"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("page lacks %q", want)
		}
	}
	b.Reset()
	_ = swimmersPage.Execute(&b, []swimmerView{})
	if !strings.Contains(b.String(), "No swimmers are linked") {
		t.Error("empty page")
	}
}
