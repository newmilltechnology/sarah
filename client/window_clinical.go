//go:build !assembly || m_clinical

package main

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/client/coreclient"
)

// The clinical layer's part of the window: session notes and the care
// team on a client's page, and the care-team notice on the client list.
// A build without the clinical layer has none of it.

// clinicalAPI is the server calls this part makes (coreclient's clinical
// file).
type clinicalAPI interface {
	Notes(ctx context.Context, clientID string) ([]coreclient.Note, error)
	WriteNote(ctx context.Context, clientID, kind, amends, sessionDate, body string) (string, error)
	CareTeam(ctx context.Context, clientID string) ([]coreclient.Member, error)
	AddToCareTeam(ctx context.Context, clientID, clinicianID string) (string, error)
	EndCareTeam(ctx context.Context, memberID string) error
	PendingCareTeam(ctx context.Context) ([]coreclient.Member, error)
}

func (h *liveHandler) clinicalAPI() (clinicalAPI, bool) {
	c, ok := h.api.(clinicalAPI)
	return c, ok
}

type memberView struct {
	coreclient.Member
	Name string
}

type noteView struct {
	coreclient.Note
	Author    string
	Addendums []noteView
}

// clinicalChart is the part's data on a client's page.
type clinicalChart struct {
	Team       []memberView
	TeamError  string
	Notes      []noteView
	NotesError string
	Clinicians []coreclient.Staff
}

// noteBodyLimit is the largest note form the window takes.
const noteBodyLimit = 160 << 10

func init() {
	registerChartPart(chartPart{
		Name: "clinical",
		Load: loadClinicalChart,
		Actions: map[string]func(h *liveHandler, r *http.Request, id string) (string, string, error){
			"notes":         writeNoteAction,
			"care-team":     addCareTeamAction,
			"care-team/end": endCareTeamAction,
		},
		BodyLimit:  map[string]int64{"notes": noteBodyLimit},
		ListNotice: careTeamNotice,
	})
	livePageParts["chart"] = append(livePageParts["chart"], `{{define "chart_main_parts"}}{{$c := .Data.Client}}{{$d := .Data}}{{$p := index .Data.Parts "clinical"}}
    <section class="panel">
      <h2>Session notes</h2>
      {{if $p.NotesError}}<p class="empty">{{$p.NotesError}}</p>{{else}}
      {{if $d.CanWrite}}<form class="record" method="post" action="/clients/{{$c.ID}}/notes">
        <div class="row"><label>Session date <input type="date" name="session_date" value="{{$d.Today}}"></label></div>
        <label>Note <textarea name="body" rows="8"></textarea></label>
        <button type="submit">Save note</button>
        <span class="hint">A saved note cannot be changed. Correct it with an addendum.</span>
      </form>{{end}}
      {{range $p.Notes}}<article class="note">
        <header>{{.SessionDate}} · {{.Author}} · saved {{stamp .CreatedAt}}</header>
        <p class="body">{{.Body}}</p>
        {{range .Addendums}}<div class="addendum"><header>Addendum · {{.Author}} · {{stamp .CreatedAt}}</header><p class="body">{{.Body}}</p></div>{{end}}
        {{if $d.CanWrite}}<details class="add"><summary>Add an addendum</summary><form class="record" method="post" action="/clients/{{$c.ID}}/notes">
          <input type="hidden" name="amends" value="{{.ID}}"><input type="hidden" name="session_date" value="{{.SessionDate}}">
          <label>Addendum <textarea name="body" rows="3"></textarea></label>
          <button type="submit">Save addendum</button>
        </form></details>{{end}}
      </article>{{else}}<p class="empty">No notes yet.</p>{{end}}
      {{end}}
    </section>
{{end}}{{define "chart_side_parts"}}{{$c := .Data.Client}}{{$d := .Data}}{{$p := index .Data.Parts "clinical"}}
    <section class="panel">
      <h2>Care team</h2>
      {{if $p.TeamError}}<p class="empty">{{$p.TeamError}}</p>{{end}}
      <ul class="list">
      {{range $p.Team}}<li><span>{{.Name}}{{if .Pending}} <span class="pill pending">waiting for the audit log</span>{{end}}</span>
        {{if $d.IsAdmin}}<form class="inline" method="post" action="/clients/{{$c.ID}}/care-team/end"><input type="hidden" name="member_id" value="{{.ID}}"><button type="submit" class="quiet">Remove</button></form>{{end}}</li>
      {{else}}<li class="empty">No one yet.</li>{{end}}
      </ul>
      {{if $d.IsAdmin}}<form class="stack" method="post" action="/clients/{{$c.ID}}/care-team">
        <select name="clinician_id">{{range $p.Clinicians}}<option value="{{.ID}}">{{.DisplayName}}</option>{{end}}</select>
        <button type="submit">Add to care team</button>
      </form>{{end}}
    </section>
{{end}}`)
}

func loadClinicalChart(h *liveHandler, r *http.Request, in chartIn) any {
	var v clinicalChart
	names := map[string]string{}
	for _, s := range in.Staff {
		names[s.ID] = s.DisplayName
		if s.Role == "clinician" {
			v.Clinicians = append(v.Clinicians, s)
		}
	}
	api, ok := h.clinicalAPI()
	if !ok {
		v.TeamError, v.NotesError = "Not in this build.", "Not in this build."
		return v
	}
	ctx := r.Context()
	if team, err := api.CareTeam(ctx, in.ID); err == nil {
		for _, m := range team {
			v.Team = append(v.Team, memberView{Member: m, Name: nameOr(names, m.ClinicianID)})
		}
	} else {
		v.TeamError = friendly(err)
	}
	if notes, err := api.Notes(ctx, in.ID); err == nil {
		v.Notes = threadNotes(notes, names)
	} else {
		v.NotesError = friendly(err)
	}
	return v
}

func writeNoteAction(h *liveHandler, r *http.Request, id string) (string, string, error) {
	api, ok := h.clinicalAPI()
	if !ok {
		return "", "Not in this build.", nil
	}
	kind := "session"
	amends := strings.TrimSpace(r.FormValue("amends"))
	if amends != "" {
		kind = "addendum"
	}
	body := strings.TrimSpace(r.FormValue("body"))
	if body == "" {
		return "", "Write the note first.", nil
	}
	_, err := api.WriteNote(r.Context(), id, kind, amends, strings.TrimSpace(r.FormValue("session_date")), body)
	return "Note saved. It cannot be changed; add an addendum to correct it.", "", err
}

func addCareTeamAction(h *liveHandler, r *http.Request, id string) (string, string, error) {
	api, ok := h.clinicalAPI()
	if !ok {
		return "", "Not in this build.", nil
	}
	_, err := api.AddToCareTeam(r.Context(), id, r.FormValue("clinician_id"))
	return "Added to the care team.", "", err
}

func endCareTeamAction(h *liveHandler, r *http.Request, id string) (string, string, error) {
	api, ok := h.clinicalAPI()
	if !ok {
		return "", "Not in this build.", nil
	}
	err := api.EndCareTeam(r.Context(), r.FormValue("member_id"))
	return "Removed from the care team.", "", err
}

// careTeamNotice is the client list's line about care-team changes still
// waiting for the audit log.
func careTeamNotice(h *liveHandler, r *http.Request) string {
	api, ok := h.clinicalAPI()
	if !ok {
		return ""
	}
	pending, err := api.PendingCareTeam(r.Context())
	if err != nil || len(pending) == 0 {
		return ""
	}
	return strconv.Itoa(len(pending)) + " care-team change(s) waiting for the audit log. They take effect once recorded."
}

// threadNotes puts each addendum under the note it amends, newest note
// first.
func threadNotes(list []coreclient.Note, names map[string]string) []noteView {
	byID := map[string]int{}
	var out []noteView
	for _, n := range list {
		if n.Kind == "session" {
			byID[n.ID] = len(out)
			out = append(out, noteView{Note: n, Author: nameOr(names, n.AuthorUserID)})
		}
	}
	for _, n := range list {
		if n.Kind == "addendum" {
			if i, ok := byID[n.AmendsNoteID]; ok {
				out[i].Addendums = append(out[i].Addendums, noteView{Note: n, Author: nameOr(names, n.AuthorUserID)})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
