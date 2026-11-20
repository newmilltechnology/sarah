// Package propfield is the maintenance tech's and vendor's phone pages:
// their jobs, starting and finishing one, and sending before and after
// photos and videos. The core's field layer signs the worker in and hands
// each page the caller; this package never reads a cookie or a password.
// The pages show a job's repair and address, never the resident.
package propfield

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/portal/portalweb"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/phiguard"
)

// Prefix is where the pages live, under the core's /portal/field/.
const Prefix = "/portal/field/property/"

// UploadsPath is the core's field upload route the script sends files to,
// and where a finished file is read.
const UploadsPath = "/portal/field/uploads"

// ScriptPath is the one same-origin script of the pages.
const ScriptPath = Prefix + "field.js"

//go:embed static/field.js
var fieldJS []byte

// Handler is a page given the signed-in field worker.
type Handler func(w http.ResponseWriter, r *http.Request, a authz.Actor)

// Route is one page for the field layer's Handle.
type Route struct {
	Pattern string
	Handler Handler
}

type pages struct{ svc *propsvc.Service }

// Routes are the phone pages over svc.
func Routes(svc *propsvc.Service) []Route {
	p := &pages{svc: svc}
	return []Route{
		{"GET " + Prefix + "jobs", p.jobs},
		{"GET " + Prefix + "jobs/{id}", p.job},
		{"POST " + Prefix + "jobs/{id}/move", p.move},
		{"POST " + Prefix + "jobs/{id}/media", p.mediaStart},
		{"GET " + ScriptPath, p.script},
	}
}

// --- pages

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"when":   when,
	"status": statusWord,
	"cat":    func(c property.Category) string { return words(string(c)) },
	"prio":   func(p property.Priority) string { return words(string(p)) },
	"phase":  func(p property.Phase) string { return words(string(p)) },
	"media":  func(k property.MediaKind) string { return words(string(k)) },
}).Parse(`
{{define "jobs"}}<h1>My jobs</h1>
{{if not .}}<p class="muted">No open jobs.</p>{{end}}
{{range .}}<section class="field">
<h2><a href="` + Prefix + `jobs/{{.ID}}">{{.Summary}}</a></h2>
{{if .Emergency}}<p class="error">Emergency</p>{{end}}
<p>{{.PropertyName}}, unit {{.UnitLabel}}<br>{{.Street}}{{if .City}}, {{.City}}{{end}}</p>
<p class="muted">{{status .Status}} · {{cat .Category}} · {{prio .Priority}}{{if .ScheduledFor}} · {{when .ScheduledFor}}{{end}}</p>
</section>
{{end}}
<form method="post" action="/portal/field/signout"><button>Sign out</button></form>{{end}}

{{define "job"}}{{$j := .Job}}<p><a href="` + Prefix + `jobs">My jobs</a></p>
<h1>{{$j.Summary}}</h1>
{{if $j.Emergency}}<p class="error">Emergency</p>{{end}}
<p>{{$j.PropertyName}}, unit {{$j.UnitLabel}}<br>{{$j.Street}}{{if $j.City}}, {{$j.City}}{{end}}{{if $j.Region}}, {{$j.Region}}{{end}} {{$j.PostalCode}}</p>
<p class="muted">{{status $j.Status}} · {{cat $j.Category}} · {{prio $j.Priority}}{{if $j.ScheduledFor}} · {{when $j.ScheduledFor}}{{end}}</p>
{{if $j.Details}}<p>{{$j.Details}}</p>{{end}}

<h2>Photos and videos</h2>
{{if not .Media}}<p class="muted">None yet.</p>{{end}}
<ul>{{range .Media}}<li><a href="` + UploadsPath + `/{{.UploadID}}">{{phase .Phase}} {{media .Kind}}</a> · received {{when .ReceivedAt}}{{if .Location}} · location kept{{else}} · no location{{end}}</li>{{end}}</ul>
<form id="media" data-job="{{$j.ID}}" class="field">
<label for="phase">When</label>
<select id="phase" name="phase"><option value="before">Before</option><option value="after">After</option><option value="other">Other</option></select>
<label for="file">Photo or video (about 2 minutes at most)</label>
<input id="file" name="file" type="file" accept="image/jpeg,image/png,image/heic,video/mp4,video/quicktime" capture="environment" required>
<button>Send</button>
<p id="media-status" class="notice" role="status" hidden></p>
</form>

<h2>Job</h2>
{{if .CanStart}}<form method="post" action="` + Prefix + `jobs/{{$j.ID}}/move"><input type="hidden" name="to" value="in_progress"><button>Start job</button></form>{{end}}
<form method="post" action="` + Prefix + `jobs/{{$j.ID}}/move"><input type="hidden" name="to" value="done"><button>Mark done</button></form>
<p class="muted">Add the after photos before marking it done: a finished job leaves this list.</p>{{end}}

{{define "error"}}<h1>{{.}}</h1><p><a href="` + Prefix + `jobs">My jobs</a></p>{{end}}
`))

type jobView struct {
	Job      propsvc.Job
	Media    []property.Media
	CanStart bool
}

func (p *pages) jobs(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := p.svc.MyJobs(r.Context(), a)
	if err != nil {
		pageError(w, err)
		return
	}
	render(w, http.StatusOK, "My jobs", "jobs", list)
}

func (p *pages) job(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		pageError(w, propsvc.ErrNotFoundClient)
		return
	}
	j, err := p.svc.MyJob(r.Context(), a, id)
	if err != nil {
		pageError(w, err)
		return
	}
	media, err := p.svc.RequestMedia(r.Context(), a, id)
	if err != nil {
		pageError(w, err)
		return
	}
	can := j.Status != property.InProgress && property.RequestTransition(j.Status, property.InProgress) == nil
	render(w, http.StatusOK, "Job", "job", jobView{Job: j, Media: media, CanStart: can})
}

// move takes the page's form: to = in_progress or done. A done job leaves
// the worker's list, so it goes back there.
func (p *pages) move(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if !ids.IsUUID(id) || r.ParseForm() != nil {
		pageError(w, propsvc.ErrNotFoundClient)
		return
	}
	to := property.RequestStatus(r.PostForm.Get("to"))
	if to != property.InProgress && to != property.Done {
		pageError(w, propsvc.ErrInvalid)
		return
	}
	if _, err := p.svc.MoveMyJob(r.Context(), a, id, to); err != nil {
		pageError(w, err)
		return
	}
	next := Prefix + "jobs/" + id
	if to == property.Done {
		next = Prefix + "jobs"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// mediaBody is what the script sends before an upload.
type mediaBody struct {
	Kind      string   `json:"kind"`
	Phase     string   `json:"phase"`
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	AccuracyM *float64 `json:"accuracy_m"`
}

// mediaReply tells the script the ref and kind of the upload to make.
type mediaReply struct {
	ID         string `json:"id"`
	Module     string `json:"module"`
	UploadKind string `json:"upload_kind"`
}

// mediaStart makes the media row for one file on the worker's own job, with
// the phone's location as the phone gave it, or none.
func (p *pages) mediaStart(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		jsonError(w, propsvc.ErrNotFoundClient)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		jsonError(w, propsvc.ErrInvalid)
		return
	}
	var b mediaBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil {
		jsonError(w, propsvc.ErrInvalid)
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		jsonError(w, propsvc.ErrInvalid)
		return
	}
	in := propsvc.MediaInput{Kind: property.MediaKind(b.Kind), Phase: property.Phase(b.Phase)}
	if (b.Latitude == nil) != (b.Longitude == nil) || b.Latitude == nil && b.AccuracyM != nil {
		jsonError(w, propsvc.ErrInvalid)
		return
	}
	if b.Latitude != nil {
		in.Location = &property.Location{Latitude: *b.Latitude, Longitude: *b.Longitude}
		if b.AccuracyM != nil {
			in.Location.AccuracyM = *b.AccuracyM
		}
	}
	m, err := p.svc.StartMedia(r.Context(), a, id, in)
	if err != nil {
		jsonError(w, err)
		return
	}
	kind := propsvc.KindRequestPhoto
	if m.Kind == property.Video {
		kind = propsvc.KindRequestVideo
	}
	writeJSON(w, http.StatusCreated, mediaReply{ID: m.ID, Module: propsvc.UploadModule, UploadKind: kind})
}

func (p *pages) script(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(fieldJS)
}

// --- helpers

func render(w http.ResponseWriter, status int, title, name string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "internal", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if err := portalweb.RenderShellStatus(w, status, portalweb.ShellPage{Title: title, Main: template.HTML(buf.String()), Scripts: []string{ScriptPath}}); err != nil {
		http.Error(w, "internal", http.StatusInternalServerError)
	}
}

// statusOf maps a service error to a status and its client code only.
func statusOf(err error) (int, phiguard.Code) {
	code := phiguard.ClientOf(err).Code
	switch code {
	case phiguard.ErrNotFound:
		return http.StatusNotFound, code
	case phiguard.ErrForbidden:
		return http.StatusForbidden, code
	case phiguard.ErrInvalid:
		return http.StatusBadRequest, code
	case phiguard.ErrUnauthenticated:
		return http.StatusUnauthorized, code
	}
	return http.StatusInternalServerError, phiguard.ErrInternal
}

var errorTitles = map[phiguard.Code]string{
	phiguard.ErrNotFound:        "That job is not on your list.",
	phiguard.ErrForbidden:       "You can't do that here.",
	phiguard.ErrInvalid:         "That can't be done to this job now.",
	phiguard.ErrUnauthenticated: "Please sign in again.",
	phiguard.ErrInternal:        "Something went wrong. Try again.",
}

func pageError(w http.ResponseWriter, err error) {
	status, code := statusOf(err)
	render(w, status, "Jobs", "error", errorTitles[code])
}

func jsonError(w http.ResponseWriter, err error) {
	status, code := statusOf(err)
	writeJSON(w, status, map[string]string{"error": string(code)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// when shows a time in UTC; the script rewrites it in the phone's own zone.
func when(t *time.Time) template.HTML {
	if t == nil {
		return ""
	}
	u := t.UTC()
	s := template.HTMLEscapeString(u.Format(time.RFC3339))
	return template.HTML(`<time datetime="` + s + `">` + template.HTMLEscapeString(u.Format("Mon 2 Jan 15:04 UTC")) + `</time>`)
}

func words(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func statusWord(s property.RequestStatus) string {
	switch s {
	case property.Open:
		return "Approved"
	case property.InProgress:
		return "Started"
	}
	return words(string(s))
}
