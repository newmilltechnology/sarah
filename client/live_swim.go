//go:build !assembly || m_swim

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The Swim pages (the swim school build, Nicky, 2026-12-08): swimmers by
// level, a swimmer's card with their skills to mark and the move up, and
// for the owner the programme (levels and skills). They ask the server's
// swim routes, which answer 404 when the server does not carry the module;
// the pages then say swim lessons are off. A swimmer's name comes from the
// customers list; the swim routes carry ids only.

// swimAPI is what the Swim pages ask of the server. *coreclient.Client
// implements it; tests use a fake.
type swimAPI interface {
	SwimProgramme(ctx context.Context) (coreclient.SwimProgramme, error)
	SaveSwimProgramme(ctx context.Context, version int, levels []coreclient.SwimLevel) (coreclient.SwimProgramme, error)
	Swimmers(ctx context.Context) ([]coreclient.Swimmer, error)
	SaveSwimmer(ctx context.Context, customerID, levelID string, guardians []string, version int) error
	SwimProgress(ctx context.Context, customerID string) (coreclient.SwimProgress, error)
	MarkSwimSkill(ctx context.Context, customerID, skillID, mark string) error
	MoveSwimmerUp(ctx context.Context, customerID string, version int) error
}

var _ swimAPI = (*coreclient.Client)(nil)

const swimOff = "Swim lessons are off on this server."

// Notices chosen by a code in the address, never by text from it.
var swimNotices = map[string]string{
	"enrolled":  "Swimmer added.",
	"marked":    "Mark saved.",
	"up":        "Moved up a level. Well done!",
	"placed":    "Level changed.",
	"programme": "Programme saved.",
}

// The marks, in the order the card offers them, with their words.
var swimMarks = []struct{ Key, Label string }{
	{"not_yet", "Not yet"}, {"working", "Working on it"}, {"achieved", "Achieved"},
}

func swimMarkLabel(k string) string {
	for _, m := range swimMarks {
		if m.Key == k {
			return m.Label
		}
	}
	return "Not marked"
}

var swimIDRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (h *liveHandler) swimAPI() (swimAPI, bool) {
	s, ok := h.api.(swimAPI)
	return s, ok
}

func swimIsOff(err error) bool {
	var api *coreclient.APIError
	return errors.As(err, &api) && api.Status == http.StatusNotFound
}

// swimFriendly says a refusal in the module's words.
func swimFriendly(err error) string {
	var api *coreclient.APIError
	if errors.As(err, &api) {
		switch {
		case api.Code == "not_ready":
			return "Every skill of this level needs to be achieved first."
		case api.Status == http.StatusConflict:
			return "This swimmer changed since the page was read. Open the page again."
		case api.Status == http.StatusNotFound:
			return "Not found, or not yours to see."
		case api.Status == http.StatusBadRequest:
			return "That was not accepted. Check the level and the names."
		}
	}
	return friendly(err)
}

// swimRoutes serves everything under /swim.
func (h *liveHandler) swimRoutes(w http.ResponseWriter, r *http.Request) {
	s, ok := h.swimAPI()
	_, me := h.state()
	if !ok {
		h.render(w, r, "message", pageView{Title: "Swimmers", Me: me, Nav: "swim", Error: swimOff})
		return
	}
	post := r.Method == http.MethodPost
	if post {
		if err := r.ParseForm(); err != nil {
			writePlain(w, http.StatusBadRequest, "bad request\n")
			return
		}
	}
	notice := swimNotices[r.URL.Query().Get("notice")]
	path := r.URL.Path
	rest, isSwimmer := strings.CutPrefix(path, "/swim/swimmers/")
	id, action, _ := strings.Cut(rest, "/")
	switch {
	case path == "/swim" && !post:
		h.swimHome(w, r, s, me, notice, "")
	case path == "/swim/swimmers" && post:
		h.swimEnrol(w, r, s, me)
	case path == "/swim/programme" && !post:
		h.swimProgrammePage(w, r, s, me, notice, "", "")
	case path == "/swim/programme" && post:
		h.swimProgrammeSave(w, r, s, me)
	case isSwimmer && swimIDRE.MatchString(id) && action == "" && !post:
		h.swimCard(w, r, s, me, id, notice, "")
	case isSwimmer && swimIDRE.MatchString(id) && action == "mark" && post:
		h.swimMark(w, r, s, me, id)
	case isSwimmer && swimIDRE.MatchString(id) && action == "up" && post:
		h.swimUp(w, r, s, me, id)
	case isSwimmer && swimIDRE.MatchString(id) && action == "place" && post:
		h.swimPlace(w, r, s, me, id)
	default:
		writePlain(w, http.StatusNotFound, "not found\n")
	}
}

type swimPerson struct{ ID, Name string }

type swimLevelGroup struct {
	Name     string
	Ratio    int
	Swimmers []swimPerson
}

type swimHomeView struct {
	Off, Admin   bool
	Levels       []swimLevelGroup
	ActiveLevels []coreclient.SwimLevel
	Customers    []swimPerson // not yet swimmers, for the add form
	Everyone     []swimPerson // for the guardian pick
	NoProgramme  bool
}

// swimCustomerNames is every customer the user may see, by id.
func (h *liveHandler) swimCustomerNames(ctx context.Context) (map[string]string, []swimPerson, error) {
	list, err := h.api.Clients(ctx)
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	var people []swimPerson
	for _, c := range list {
		n := c.DisplayName
		if n == "" {
			n = c.LegalName
		}
		names[c.ID] = n
		if c.Status != "archived" {
			people = append(people, swimPerson{c.ID, n})
		}
	}
	sort.Slice(people, func(i, j int) bool { return people[i].Name < people[j].Name })
	return names, people, nil
}

func activeLevels(p coreclient.SwimProgramme) []coreclient.SwimLevel {
	var out []coreclient.SwimLevel
	for _, l := range p.Levels {
		if l.Active {
			out = append(out, l)
		}
	}
	return out
}

func (h *liveHandler) swimHome(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, notice, errMsg string) {
	ctx := r.Context()
	v := swimHomeView{Admin: me.Role == "admin"}
	prog, err := s.SwimProgramme(ctx)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if swimIsOff(err) {
			v.Off = true
			h.render(w, r, "swim", pageView{Title: "Swimmers", Me: me, Nav: "swim", Data: v})
			return
		}
		h.fail(w, r, err)
		return
	}
	swimmers, err := s.Swimmers(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	names, people, err := h.swimCustomerNames(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v.ActiveLevels = activeLevels(prog)
	v.NoProgramme = len(v.ActiveLevels) == 0
	at := map[string]int{}
	for _, l := range prog.Levels {
		at[l.ID] = len(v.Levels)
		v.Levels = append(v.Levels, swimLevelGroup{Name: l.Name, Ratio: l.Ratio})
	}
	enrolled := map[string]bool{}
	for _, sw := range swimmers {
		enrolled[sw.CustomerID] = true
		if i, ok := at[sw.LevelID]; ok {
			v.Levels[i].Swimmers = append(v.Levels[i].Swimmers, swimPerson{sw.CustomerID, names[sw.CustomerID]})
		}
	}
	var kept []swimLevelGroup
	for i, g := range v.Levels {
		sort.Slice(g.Swimmers, func(a, b int) bool { return g.Swimmers[a].Name < g.Swimmers[b].Name })
		if prog.Levels[i].Active || len(g.Swimmers) > 0 {
			kept = append(kept, g)
		}
	}
	v.Levels = kept
	for _, p := range people {
		if !enrolled[p.ID] {
			v.Customers = append(v.Customers, p)
		}
	}
	v.Everyone = people
	h.render(w, r, "swim", pageView{Title: "Swimmers", Me: me, Nav: "swim", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) swimEnrol(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me) {
	child, level, guardian := r.FormValue("customer"), r.FormValue("level"), r.FormValue("guardian")
	if !swimIDRE.MatchString(child) || !swimIDRE.MatchString(level) || (guardian != "" && !swimIDRE.MatchString(guardian)) {
		h.swimHome(w, r, s, me, "", "Pick the swimmer and their level.")
		return
	}
	if guardian == child {
		h.swimHome(w, r, s, me, "", "A swimmer cannot be their own parent or guardian.")
		return
	}
	var guardians []string
	if guardian != "" {
		guardians = []string{guardian}
	}
	if err := s.SaveSwimmer(r.Context(), child, level, guardians, 0); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.swimHome(w, r, s, me, "", swimFriendly(err))
		return
	}
	redirect(w, "/swim/swimmers/"+child+"?notice=enrolled")
}

type swimSkillRow struct {
	ID, Name, Mark, MarkLabel, When string
}

type swimCardView struct {
	ID, Name, Level, Next string
	Ready, Admin          bool
	Version               int
	Skills                []swimSkillRow
	Marks                 []struct{ Key, Label string }
	Moves                 []string
	Guardians             []string
	Levels                []coreclient.SwimLevel
	LevelID               string
	GuardianIDs           []string
}

func (h *liveHandler) swimCard(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, id, notice, errMsg string) {
	ctx := r.Context()
	pr, err := s.SwimProgress(ctx, id)
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.render(w, r, "message", pageView{Title: "Swimmer", Me: me, Nav: "swim", Error: swimFriendly(err)})
		return
	}
	prog, err := s.SwimProgramme(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	names, _, err := h.swimCustomerNames(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	levelName := map[string]string{}
	for _, l := range prog.Levels {
		levelName[l.ID] = l.Name
	}
	v := swimCardView{ID: id, Name: names[id], Level: pr.LevelName, Next: pr.NextLevel, Ready: pr.Ready,
		Admin: me.Role == "admin", Version: pr.Swimmer.Version, Marks: swimMarks, Levels: activeLevels(prog),
		LevelID: pr.Swimmer.LevelID, GuardianIDs: pr.Swimmer.Guardians}
	if v.Name == "" {
		v.Name = "Swimmer"
	}
	for _, sk := range pr.Skills {
		row := swimSkillRow{ID: sk.SkillID, Name: sk.Name, Mark: sk.Mark, MarkLabel: swimMarkLabel(sk.Mark)}
		if sk.At != nil {
			row.When = sk.At.In(h.loc).Format("2 Jan 2006")
		}
		v.Skills = append(v.Skills, row)
	}
	for i := len(pr.Moves) - 1; i >= 0; i-- {
		m := pr.Moves[i]
		when := m.At.In(h.loc).Format("2 Jan 2006")
		if m.Kind == "up" {
			v.Moves = append(v.Moves, when+": moved up from "+levelName[m.FromLevel]+" to "+levelName[m.ToLevel])
		} else {
			v.Moves = append(v.Moves, when+": placed in "+levelName[m.ToLevel])
		}
	}
	for _, g := range pr.Swimmer.Guardians {
		if n := names[g]; n != "" {
			v.Guardians = append(v.Guardians, n)
		}
	}
	h.render(w, r, "swimcard", pageView{Title: v.Name, Me: me, Nav: "swim", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) swimAfter(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, id, notice string, err error) {
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		h.swimCard(w, r, s, me, id, "", swimFriendly(err))
		return
	}
	redirect(w, "/swim/swimmers/"+id+"?notice="+url.QueryEscape(notice))
}

func (h *liveHandler) swimMark(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, id string) {
	skill, mark := r.FormValue("skill"), r.FormValue("mark")
	if !swimIDRE.MatchString(skill) || swimMarkLabel(mark) == "Not marked" {
		h.swimCard(w, r, s, me, id, "", "Pick a mark.")
		return
	}
	h.swimAfter(w, r, s, me, id, "marked", s.MarkSwimSkill(r.Context(), id, skill, mark))
}

func (h *liveHandler) swimUp(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, id string) {
	version, err := strconv.Atoi(r.FormValue("version"))
	if err != nil || version < 1 {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	h.swimAfter(w, r, s, me, id, "up", s.MoveSwimmerUp(r.Context(), id, version))
}

func (h *liveHandler) swimPlace(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, id string) {
	version, err := strconv.Atoi(r.FormValue("version"))
	level := r.FormValue("level")
	if err != nil || version < 1 || !swimIDRE.MatchString(level) {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	var guardians []string
	for _, g := range r.Form["guardian"] {
		if swimIDRE.MatchString(g) {
			guardians = append(guardians, g)
		}
	}
	h.swimAfter(w, r, s, me, id, "placed", s.SaveSwimmer(r.Context(), id, level, guardians, version))
}

// --- the programme, written as an outline the owner can type:
//
//	Starfish | 4
//	- Puts face in for 3 seconds
//	- Floats on back with help
//
// A line is a level ("Name | swimmers per instructor", the number
// optional) or, starting "-", a skill of the level above it. A level or
// skill keeps its id (and its swimmers' marks) while its name stays the
// same; a renamed one starts fresh and the old one is kept, retired.

const (
	swimMaxOutline = 20000
	swimMaxName    = 80
)

// programmeOutline writes the active levels and skills as the outline.
func programmeOutline(p coreclient.SwimProgramme) string {
	var b strings.Builder
	for _, l := range activeLevels(p) {
		b.WriteString(l.Name)
		if l.Ratio > 0 {
			b.WriteString(" | " + strconv.Itoa(l.Ratio))
		}
		b.WriteString("\n")
		for _, s := range l.Skills {
			if s.Active {
				b.WriteString("- " + s.Name + "\n")
			}
		}
	}
	return b.String()
}

// parseOutline reads the outline against the stored programme, keeping
// ids by name. It says what is wrong in words for the owner.
func parseOutline(text string, stored coreclient.SwimProgramme) ([]coreclient.SwimLevel, string) {
	if len(text) > swimMaxOutline {
		return nil, "The programme is too long."
	}
	levelID := map[string]string{}
	skillID := map[string]map[string]string{}
	for _, l := range stored.Levels {
		k := strings.ToLower(l.Name)
		levelID[k] = l.ID
		skillID[l.ID] = map[string]string{}
		for _, s := range l.Skills {
			skillID[l.ID][strings.ToLower(s.Name)] = s.ID
		}
	}
	var out []coreclient.SwimLevel
	seen := map[string]bool{}
	for n, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		where := "Line " + strconv.Itoa(n+1) + ": "
		if skill, ok := strings.CutPrefix(line, "-"); ok {
			skill = strings.TrimSpace(skill)
			if len(out) == 0 {
				return nil, where + "a skill needs a level above it."
			}
			if skill == "" || len([]rune(skill)) > swimMaxName {
				return nil, where + "a skill needs a name of up to 80 letters."
			}
			l := &out[len(out)-1]
			key := strings.ToLower(skill)
			if seen[l.Name+"\x00"+key] {
				return nil, where + "this level already has that skill."
			}
			seen[l.Name+"\x00"+key] = true
			l.Skills = append(l.Skills, coreclient.SwimSkill{ID: skillID[l.ID][key], Name: skill})
			continue
		}
		name, ratioText, hasRatio := strings.Cut(line, "|")
		name = strings.TrimSpace(name)
		ratio := 0
		if hasRatio {
			v, err := strconv.Atoi(strings.TrimSpace(ratioText))
			if err != nil || v < 0 || v > 20 {
				return nil, where + "swimmers per instructor is a number from 1 to 20."
			}
			ratio = v
		}
		if name == "" || len([]rune(name)) > swimMaxName {
			return nil, where + "a level needs a name of up to 80 letters."
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, where + "two levels have the same name."
		}
		seen[key] = true
		out = append(out, coreclient.SwimLevel{ID: levelID[key], Name: name, Ratio: ratio, Skills: []coreclient.SwimSkill{}})
	}
	if len(out) > 40 {
		return nil, "A programme has at most 40 levels."
	}
	for _, l := range out {
		if len(l.Skills) > 30 {
			return nil, l.Name + " has more than 30 skills."
		}
	}
	return out, ""
}

type swimProgrammeView struct {
	Off     bool
	Outline string
	Version int
}

func (h *liveHandler) swimProgrammePage(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me, notice, errMsg, outline string) {
	if me.Role != "admin" {
		h.render(w, r, "message", pageView{Title: "Programme", Me: me, Nav: "swim", Error: "Only the owner changes the programme."})
		return
	}
	prog, err := s.SwimProgramme(r.Context())
	if err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		if swimIsOff(err) {
			h.render(w, r, "swimprogramme", pageView{Title: "Programme", Me: me, Nav: "swim", Data: swimProgrammeView{Off: true}})
			return
		}
		h.fail(w, r, err)
		return
	}
	v := swimProgrammeView{Outline: outline, Version: prog.Version}
	if errMsg == "" {
		v.Outline = programmeOutline(prog)
	}
	h.render(w, r, "swimprogramme", pageView{Title: "Programme", Me: me, Nav: "swim", Notice: notice, Error: errMsg, Data: v})
}

func (h *liveHandler) swimProgrammeSave(w http.ResponseWriter, r *http.Request, s swimAPI, me coreclient.Me) {
	text := r.FormValue("outline")
	version, err := strconv.Atoi(r.FormValue("version"))
	if err != nil || version < 0 {
		writePlain(w, http.StatusBadRequest, "bad request\n")
		return
	}
	prog, err := s.SwimProgramme(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	levels, problem := parseOutline(text, prog)
	if problem != "" {
		h.swimProgrammePage(w, r, s, me, "", problem, text)
		return
	}
	if _, err := s.SaveSwimProgramme(r.Context(), version, levels); err != nil {
		if h.signedOutOn(err) {
			h.fail(w, r, err)
			return
		}
		var api *coreclient.APIError
		if errors.As(err, &api) && api.Status == http.StatusConflict {
			h.swimProgrammePage(w, r, s, me, "", "Someone saved the programme since this page was read. Your text is below; open the page again to start from theirs.", text)
			return
		}
		h.swimProgrammePage(w, r, s, me, "", swimFriendly(err), text)
		return
	}
	redirect(w, "/swim/programme?notice=programme")
}

func init() {
	livePages["swim"] = `{{define "content"}}{{$d := .Data}}<h1>Swimmers</h1>
{{if $d.Off}}<p class="empty">Swim lessons are off on this server.</p>{{else}}
{{if $d.Admin}}<p><a href="/swim/programme">Levels and skills</a></p>{{end}}
{{if $d.NoProgramme}}<p class="empty">No levels yet.{{if $d.Admin}} Set up your levels and skills first.{{else}} The owner sets up the levels first.{{end}}</p>{{end}}
{{range $d.Levels}}<section class="panel"><h2>{{.Name}}{{if .Ratio}} <span class="hint">up to {{.Ratio}} a teacher</span>{{end}}</h2>
{{if .Swimmers}}<ul>{{range .Swimmers}}<li><a href="/swim/swimmers/{{.ID}}">{{if .Name}}{{.Name}}{{else}}Swimmer{{end}}</a></li>{{end}}</ul>{{else}}<p class="empty">No swimmers at this level.</p>{{end}}</section>
{{end}}
{{if $d.ActiveLevels}}<section class="panel"><h2>Add a swimmer</h2>
{{if $d.Customers}}<form class="record" method="post" action="/swim/swimmers">
  <label>Swimmer <select name="customer" required><option value="">Pick one</option>{{range $d.Customers}}<option value="{{.ID}}">{{.Name}}</option>{{end}}</select></label>
  <label>Level <select name="level" required>{{range $d.ActiveLevels}}<option value="{{.ID}}">{{.Name}}</option>{{end}}</select></label>
  <label class="span2">Parent or guardian <select name="guardian"><option value="">None yet</option>{{range $d.Everyone}}<option value="{{.ID}}">{{.Name}}</option>{{end}}</select></label>
  <p><button type="submit">Add swimmer</button></p></form>
<p class="hint">Add the child and the parent as customers first; then pick them here.</p>
{{else}}<p class="empty">Everyone in your customers list is already a swimmer. Add the child as a customer first.</p>{{end}}</section>{{end}}
{{end}}{{end}}`
	livePages["swimcard"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/swim">Swimmers</a></div><h1>{{$d.Name}}</h1>
<p><b>{{$d.Level}}</b>{{if $d.Next}} · next: {{$d.Next}}{{end}}{{if $d.Guardians}} · parent or guardian: {{range $i, $g := $d.Guardians}}{{if $i}}, {{end}}{{$g}}{{end}}{{end}}</p>
<section class="panel"><h2>Skills</h2>
{{if $d.Skills}}<table><thead><tr><th>Skill</th><th>Now</th><th>Since</th><th>Mark</th></tr></thead><tbody>
{{range $s := $d.Skills}}<tr><td>{{$s.Name}}</td><td><span class="pill {{if eq $s.Mark "achieved"}}confirmed{{else if eq $s.Mark "working"}}active{{else}}archived{{end}}">{{$s.MarkLabel}}</span></td><td>{{$s.When}}</td>
  <td>{{range $d.Marks}}<form class="inline" method="post" action="/swim/swimmers/{{$d.ID}}/mark"><input type="hidden" name="skill" value="{{$s.ID}}"><input type="hidden" name="mark" value="{{.Key}}"><button type="submit" class="{{if ne .Key $s.Mark}}quiet{{end}}">{{.Label}}</button></form> {{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">This level has no skills yet.</p>{{end}}
{{if $d.Ready}}<form class="inline" method="post" action="/swim/swimmers/{{$d.ID}}/up"><input type="hidden" name="version" value="{{$d.Version}}"><button type="submit">Move up to {{$d.Next}}</button></form>
{{else if $d.Next}}<p class="hint">When every skill is achieved, {{$d.Name}} can move up to {{$d.Next}}.</p>{{end}}
</section>
{{if $d.Moves}}<section class="panel"><h2>Levels so far</h2><ul>{{range $d.Moves}}<li>{{.}}</li>{{end}}</ul></section>{{end}}
{{if $d.Admin}}<section class="panel"><h2>Change level</h2>
<form class="record" method="post" action="/swim/swimmers/{{$d.ID}}/place"><input type="hidden" name="version" value="{{$d.Version}}">{{range $d.GuardianIDs}}<input type="hidden" name="guardian" value="{{.}}">{{end}}
  <label>Level <select name="level">{{range $d.Levels}}<option value="{{.ID}}"{{if eq .ID $d.LevelID}} selected{{end}}>{{.Name}}</option>{{end}}</select></label>
  <p><button type="submit" class="quiet">Change level</button></p></form>
<p class="hint">For a new swimmer's first assessment, or a correction. Marks at the new level start fresh.</p></section>{{end}}
{{end}}`
	livePages["swimprogramme"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/swim">Swimmers</a></div><h1>Levels and skills</h1>
{{if $d.Off}}<p class="empty">Swim lessons are off on this server.</p>{{else}}
<p class="hint">One level per line, lowest first, with how many swimmers one teacher takes after a bar: <code>Starfish | 4</code>. Under each level, its skills, one per line starting with a dash: <code>- Floats on back for 5 seconds</code>. Renaming a skill starts it fresh; a level or skill you take out is kept for the records.</p>
<form method="post" action="/swim/programme"><input type="hidden" name="version" value="{{$d.Version}}">
<textarea name="outline" rows="24" cols="70" spellcheck="true">{{$d.Outline}}</textarea>
<p><button type="submit">Save levels and skills</button></p></form>{{end}}{{end}}`
}
