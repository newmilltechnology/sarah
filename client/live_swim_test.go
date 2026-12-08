//go:build !assembly || m_swim

package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"newmill-platform/client/coreclient"
)

const (
	swimChild    = "5a5a5a5a-0000-4000-8000-0000000000c1"
	swimParent   = "5a5a5a5a-0000-4000-8000-0000000000c2"
	swimNewChild = "5a5a5a5a-0000-4000-8000-0000000000c3"
	swimLevel1   = "5a5a5a5a-0000-4000-8000-0000000000d1"
	swimLevel2   = "5a5a5a5a-0000-4000-8000-0000000000d2"
	swimSkill1   = "5a5a5a5a-0000-4000-8000-0000000000e1"
	swimSkill2   = "5a5a5a5a-0000-4000-8000-0000000000e2"
)

// swimFake is the window's fake server in the swim school build.
type swimFake struct {
	*fakeAPI
	off      bool
	ready    bool
	saved    []coreclient.SwimLevel
	conflict bool
}

func (s *swimFake) Me(ctx context.Context) (coreclient.Me, error) {
	me, err := s.fakeAPI.Me(ctx)
	me.Build = "swimschool"
	return me, err
}

func (s *swimFake) Clients(ctx context.Context) ([]coreclient.ClientSummary, error) {
	return []coreclient.ClientSummary{{ID: swimChild, DisplayName: "SYNTH <Pip>", Status: "active"},
		{ID: swimParent, DisplayName: "SYNTH Parent", Status: "active"},
		{ID: swimNewChild, DisplayName: "SYNTH Wren", Status: "active"}}, nil
}

func (s *swimFake) programme() coreclient.SwimProgramme {
	return coreclient.SwimProgramme{Version: 3, Levels: []coreclient.SwimLevel{
		{ID: swimLevel1, Name: "SYNTH Starfish", Ratio: 4, Active: true, Skills: []coreclient.SwimSkill{
			{ID: swimSkill1, Name: "SYNTH Float", Active: true}, {ID: swimSkill2, Name: "SYNTH Bubbles", Active: true}}},
		{ID: swimLevel2, Name: "SYNTH Turtle", Ratio: 6, Active: true, Skills: []coreclient.SwimSkill{}},
	}}
}

func (s *swimFake) SwimProgramme(ctx context.Context) (coreclient.SwimProgramme, error) {
	if s.off {
		return coreclient.SwimProgramme{}, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	return s.programme(), nil
}
func (s *swimFake) SaveSwimProgramme(ctx context.Context, version int, levels []coreclient.SwimLevel) (coreclient.SwimProgramme, error) {
	if s.conflict {
		return coreclient.SwimProgramme{}, &coreclient.APIError{Status: 409, Code: "conflict"}
	}
	s.log("programme:" + strconv.Itoa(version))
	s.saved = levels
	return s.programme(), nil
}
func (s *swimFake) Swimmers(ctx context.Context) ([]coreclient.Swimmer, error) {
	return []coreclient.Swimmer{{CustomerID: swimChild, LevelID: swimLevel1, Guardians: []string{swimParent}, Version: 2}}, nil
}
func (s *swimFake) SaveSwimmer(ctx context.Context, customerID, levelID string, guardians []string, version int) error {
	s.log("swimmer:" + customerID + ":" + levelID + ":" + strings.Join(guardians, ",") + ":" + strconv.Itoa(version))
	return nil
}
func (s *swimFake) SwimProgress(ctx context.Context, customerID string) (coreclient.SwimProgress, error) {
	if customerID != swimChild {
		return coreclient.SwimProgress{}, &coreclient.APIError{Status: 404, Code: "not_found"}
	}
	at := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	mark := "working"
	if s.ready {
		mark = "achieved"
	}
	return coreclient.SwimProgress{Swimmer: coreclient.Swimmer{CustomerID: swimChild, LevelID: swimLevel1, Guardians: []string{swimParent}, Version: 2},
		LevelName: "SYNTH Starfish", NextLevel: "SYNTH Turtle", Ready: s.ready,
		Skills: []coreclient.SwimSkillProgress{{SkillID: swimSkill1, Name: "SYNTH Float", Mark: "achieved", At: &at}, {SkillID: swimSkill2, Name: "SYNTH Bubbles", Mark: mark}},
		Moves:  []coreclient.SwimMove{{Kind: "placed", ToLevel: swimLevel1, At: at}}}, nil
}
func (s *swimFake) MarkSwimSkill(ctx context.Context, customerID, skillID, mark string) error {
	s.log("mark:" + customerID + ":" + skillID + ":" + mark)
	return nil
}
func (s *swimFake) MoveSwimmerUp(ctx context.Context, customerID string, version int) error {
	if !s.ready {
		return &coreclient.APIError{Status: 409, Code: "not_ready"}
	}
	s.log("up:" + customerID + ":" + strconv.Itoa(version))
	return nil
}

func (s *swimFake) called(c string) bool {
	for _, x := range s.calls {
		if x == c {
			return true
		}
	}
	return false
}

func signedInSwim(t *testing.T, role string) (*liveHandler, *swimFake) {
	t.Helper()
	s := &swimFake{fakeAPI: &fakeAPI{role: role}}
	h := newLiveHandler(s, time.UTC)
	h.clock = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	send(h, http.MethodPost, "/signin", url.Values{"clinic": {fakeClinic}, "email": {"synth@example.test"}, "password": {"SYNTH-right"}})
	if rec := send(h, http.MethodPost, "/signin/code", url.Values{"code": {"123456"}}); rec.Header().Get("Location") != "/" {
		t.Fatalf("sign-in went to %q", rec.Header().Get("Location"))
	}
	return h, s
}

func TestSwimHomeAndEnrol(t *testing.T) {
	h, s := signedInSwim(t, "front_desk")
	body := send(h, http.MethodGet, "/swim", nil).Body.String()
	if !strings.Contains(body, `href="/swim">Swimmers</a>`) || !strings.Contains(body, "SYNTH Starfish") || !strings.Contains(body, "up to 4 a teacher") ||
		!strings.Contains(body, "SYNTH &lt;Pip&gt;") || !strings.Contains(body, "No swimmers at this level.") || strings.Contains(body, "Levels and skills</a>") {
		t.Fatalf("home = %s", body)
	}
	// Only customers who are not swimmers yet are offered as swimmers.
	if strings.Count(body, `<option value="`+swimChild+`">`) != 1 || strings.Count(body, `<option value="`+swimNewChild+`">`) != 2 {
		t.Fatal("swimmer pick offers the wrong people")
	}
	rec := send(h, http.MethodPost, "/swim/swimmers", url.Values{"customer": {swimNewChild}, "level": {swimLevel1}, "guardian": {swimParent}})
	if rec.Header().Get("Location") != "/swim/swimmers/"+swimNewChild+"?notice=enrolled" || !s.called("swimmer:"+swimNewChild+":"+swimLevel1+":"+swimParent+":0") {
		t.Fatalf("enrol = %q %v", rec.Header().Get("Location"), s.calls)
	}
	if body := send(h, http.MethodPost, "/swim/swimmers", url.Values{"customer": {swimNewChild}, "level": {swimLevel1}, "guardian": {swimNewChild}}).Body.String(); !strings.Contains(body, "their own parent") {
		t.Fatal("own guardian not refused")
	}
	if body := send(h, http.MethodPost, "/swim/swimmers", url.Values{"customer": {"x"}}).Body.String(); !strings.Contains(body, "Pick the swimmer") {
		t.Fatal("bad pick not refused")
	}
	s.off = true
	if body := send(h, http.MethodGet, "/swim", nil).Body.String(); !strings.Contains(body, "Swim lessons are off") {
		t.Fatal("off not shown")
	}
}

func TestSwimCardMarksAndMoveUp(t *testing.T) {
	h, s := signedInSwim(t, "front_desk")
	body := send(h, http.MethodGet, "/swim/swimmers/"+swimChild, nil).Body.String()
	if !strings.Contains(body, "<h1>SYNTH &lt;Pip&gt;</h1>") || !strings.Contains(body, "SYNTH Parent") || !strings.Contains(body, "Working on it") ||
		!strings.Contains(body, "1 Dec 2026") || !strings.Contains(body, "can move up to SYNTH Turtle") || strings.Contains(body, "Change level") {
		t.Fatalf("card = %s", body)
	}
	rec := send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/mark", url.Values{"skill": {swimSkill2}, "mark": {"achieved"}})
	if rec.Header().Get("Location") != "/swim/swimmers/"+swimChild+"?notice=marked" || !s.called("mark:"+swimChild+":"+swimSkill2+":achieved") {
		t.Fatalf("mark = %q", rec.Header().Get("Location"))
	}
	if body := send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/mark", url.Values{"skill": {swimSkill2}, "mark": {"great"}}).Body.String(); !strings.Contains(body, "Pick a mark") {
		t.Fatal("bad mark not refused")
	}
	if body := send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/up", url.Values{"version": {"2"}}).Body.String(); !strings.Contains(body, "needs to be achieved first") {
		t.Fatal("not-ready move not explained")
	}
	s.ready = true
	if body := send(h, http.MethodGet, "/swim/swimmers/"+swimChild, nil).Body.String(); !strings.Contains(body, "Move up to SYNTH Turtle</button>") {
		t.Fatal("no move-up button when ready")
	}
	rec = send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/up", url.Values{"version": {"2"}})
	if rec.Header().Get("Location") != "/swim/swimmers/"+swimChild+"?notice=up" || !s.called("up:"+swimChild+":2") {
		t.Fatalf("up = %q", rec.Header().Get("Location"))
	}
	if body := send(h, http.MethodGet, "/swim/swimmers/"+swimNewChild, nil).Body.String(); !strings.Contains(body, "Not found") {
		t.Fatal("unknown swimmer")
	}
	if rec := send(h, http.MethodGet, "/swim/swimmers/nope", nil); rec.Code != 404 {
		t.Fatalf("bad id = %d", rec.Code)
	}
}

func TestSwimOwnerPlacesAndEditsProgramme(t *testing.T) {
	h, s := signedInSwim(t, "admin")
	body := send(h, http.MethodGet, "/swim/swimmers/"+swimChild, nil).Body.String()
	if !strings.Contains(body, "Change level") {
		t.Fatal("owner cannot change level")
	}
	rec := send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/place", url.Values{"version": {"2"}, "level": {swimLevel2}, "guardian": {swimParent}})
	if rec.Header().Get("Location") != "/swim/swimmers/"+swimChild+"?notice=placed" || !s.called("swimmer:"+swimChild+":"+swimLevel2+":"+swimParent+":2") {
		t.Fatalf("place = %q %v", rec.Header().Get("Location"), s.calls)
	}
	body = send(h, http.MethodGet, "/swim/programme", nil).Body.String()
	if !strings.Contains(body, "SYNTH Starfish | 4\n- SYNTH Float\n- SYNTH Bubbles\nSYNTH Turtle | 6\n") {
		t.Fatalf("outline = %s", body)
	}
	outline := "SYNTH Starfish | 4\n- synth float\n- SYNTH Kick\nSYNTH Dolphin\n- SYNTH Dive\n"
	rec = send(h, http.MethodPost, "/swim/programme", url.Values{"version": {"3"}, "outline": {outline}})
	if rec.Header().Get("Location") != "/swim/programme?notice=programme" || !s.called("programme:3") {
		t.Fatalf("save = %q", rec.Header().Get("Location"))
	}
	if len(s.saved) != 2 || s.saved[0].ID != swimLevel1 || s.saved[0].Skills[0].ID != swimSkill1 || s.saved[0].Skills[1].ID != "" ||
		s.saved[1].ID != "" || s.saved[1].Ratio != 0 || s.saved[1].Skills[0].Name != "SYNTH Dive" {
		t.Fatalf("saved %+v", s.saved)
	}
	for text, want := range map[string]string{
		"- SYNTH Orphan\n":                "needs a level above it",
		"SYNTH A | 99\n":                  "1 to 20",
		"SYNTH A\nsynth a\n":              "same name",
		"SYNTH A\n- SYNTH x\n- synth X\n": "already has that skill",
	} {
		if body := send(h, http.MethodPost, "/swim/programme", url.Values{"version": {"3"}, "outline": {text}}).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%q: no %q", text, want)
		}
	}
	s.conflict = true
	if body := send(h, http.MethodPost, "/swim/programme", url.Values{"version": {"3"}, "outline": {outline}}).Body.String(); !strings.Contains(body, "Someone saved") || !strings.Contains(body, "SYNTH Kick") {
		t.Fatal("conflict lost the owner's text")
	}
	hd, _ := signedInSwim(t, "front_desk")
	if body := send(hd, http.MethodGet, "/swim/programme", nil).Body.String(); !strings.Contains(body, "Only the owner") {
		t.Fatal("desk reached the programme")
	}
}

func TestSwimLinkByBuildAndRole(t *testing.T) {
	for _, c := range []struct {
		build, role string
		want        bool
	}{{"swimschool", "admin", true}, {"swimschool", "instructor", true}, {"swimschool", "front_desk", true}, {"swimschool", "clinician", false},
		{"property", "admin", false}, {"construction", "front_desk", false}, {"neutral", "admin", false}} {
		if swimRole(coreclient.Me{Build: c.build, Role: c.role}) != c.want {
			t.Errorf("%s %s: link %v", c.build, c.role, !c.want)
		}
	}
}

// An instructor sees the Swimmers link and marks skills.
func TestSwimInstructorMarks(t *testing.T) {
	h, s := signedInSwim(t, "instructor")
	body := send(h, http.MethodGet, "/swim/swimmers/"+swimChild, nil).Body.String()
	if !strings.Contains(body, `href="/swim">Swimmers</a>`) || strings.Contains(body, "Change level") {
		t.Fatalf("instructor card = %s", body)
	}
	rec := send(h, http.MethodPost, "/swim/swimmers/"+swimChild+"/mark", url.Values{"skill": {swimSkill1}, "mark": {"working"}})
	if rec.Header().Get("Location") != "/swim/swimmers/"+swimChild+"?notice=marked" || !s.called("mark:"+swimChild+":"+swimSkill1+":working") {
		t.Fatalf("instructor mark = %q", rec.Header().Get("Location"))
	}
}
