//go:build !assembly || m_construction

package main

// The construction pages' templates. Every value is escaped by
// html/template; nothing from the server is trusted as markup.

const conSiteFilter = `{{define "sitefilter"}}<form class="inline" method="get"><select name="site"><option value="">Every site</option>{{range .}}<option value="{{.ID}}"{{if .Selected}} selected{{end}}>{{.Name}}{{if .Closed}} (closed){{end}}</option>{{end}}</select> <button type="submit" class="quiet">Show</button></form>{{end}}`

const conSiteSelect = `{{define "siteselect"}}<select name="site" required><option value="">Pick a site</option>{{range .}}<option value="{{.ID}}"{{if .Selected}} selected{{end}}>{{.Name}}</option>{{end}}</select>{{end}}`

func init() {
	livePages["sites"] = `{{define "content"}}{{$d := .Data}}<h1>Sites</h1>
{{if $d.Active}}<table><thead><tr><th>Site</th><th>Address</th><th>Nearest hospital</th><th></th></tr></thead><tbody>
{{range $d.Active}}<tr><td class="name"><a href="/sites/{{.ID}}">{{.Name}}</a></td><td>{{.Info.Address}}</td><td>{{.Info.Hospital}}</td>
  <td><a href="/site-logs?site={{.ID}}">Logs</a> · <a href="/safety?site={{.ID}}">Safety</a> · <a href="/board?site={{.ID}}">Board</a></td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No active sites yet.</p>{{end}}
{{if $d.Closed}}<details><summary>Closed sites ({{len $d.Closed}})</summary><ul>{{range $d.Closed}}<li><a href="/sites/{{.ID}}">{{.Name}}</a></li>{{end}}</ul></details>{{end}}
<section class="panel"><h2>Add a site</h2>
{{if not $d.Admin}}<p class="hint">Give it a name. The office fills in the emergency information.</p>{{end}}
<form class="record" method="post" action="/sites">
  <label class="span2">Name <input name="name" maxlength="120" required value="{{$d.Form.Name}}"></label>
  {{if $d.Admin}}{{template "siteinfo" $d.Form.Info}}{{end}}
  <p><button type="submit">Add site</button></p></form></section>{{end}}` + conSiteInfo
	livePages["site"] = `{{define "content"}}{{$d := .Data}}{{$s := $d.Site}}<div class="crumbs"><a href="/sites">Sites</a></div>
<h1>{{$s.Name}}{{if eq $s.Status "closed"}} <span class="pill archived">closed</span>{{end}}</h1>
<p><a href="/site-logs?site={{$s.ID}}">Site logs</a> · <a href="/safety?site={{$s.ID}}">Safety checks</a> · <a href="/board?site={{$s.ID}}">Crew board</a> · <a href="/site-logs/new?site={{$s.ID}}">Write today's log</a> · <a href="/safety/new?site={{$s.ID}}">Do a safety check</a></p>
<section class="panel"><h2>In an emergency</h2>
<dl class="facts"><dt>Site address</dt><dd>{{or $s.Info.Address "Not filled in"}}</dd>
<dt>GPS</dt><dd>{{or $s.Info.GPS "Not filled in"}}</dd>
<dt>Nearest hospital</dt><dd>{{or $s.Info.Hospital "Not filled in"}}{{if $s.Info.HospitalAddress}}, {{$s.Info.HospitalAddress}}{{end}}{{if $s.Info.HospitalPhone}}, {{$s.Info.HospitalPhone}}{{end}}</dd>
<dt>Cell coverage</dt><dd>{{or $s.Info.Cell "Not filled in"}}</dd>
{{if $s.Info.Notes}}<dt>Notes</dt><dd>{{$s.Info.Notes}}</dd>{{end}}</dl></section>
<section class="panel"><h2>Supervisors and safety reps</h2>
{{if $d.Leads}}<ul>{{range $d.Leads}}<li>{{.Name}}, {{.Position}}</li>{{end}}</ul>{{else}}<p class="empty">None named yet.</p>{{end}}
{{if $d.Admin}}<form class="record" method="post" action="/sites/{{$s.ID}}/leads">
{{range $d.Staff}}{{$uid := .ID}}<label>{{.DisplayName}} <input type="hidden" name="user" value="{{.ID}}"><select name="pos_{{.ID}}"><option value="">No position</option>
  {{range $k, $v := $d.Positions}}<option value="{{$k}}"{{range $s.Leads}}{{if and (eq .UserID $uid) (eq .Position $k)}} selected{{end}}{{end}}>{{$v}}</option>{{end}}</select></label>
{{end}}<p><button type="submit">Save positions</button></p></form>{{end}}</section>
{{if $d.Admin}}<section class="panel"><h2>Change the site</h2>
<form class="record" method="post" action="/sites/{{$s.ID}}">
  <label>Name <input name="name" maxlength="120" required value="{{$s.Name}}"></label>
  <label>State <select name="status"><option value="active"{{if eq $s.Status "active"}} selected{{end}}>Active</option><option value="closed"{{if eq $s.Status "closed"}} selected{{end}}>Closed</option></select></label>
  {{template "siteinfo" $s.Info}}
  <p><button type="submit">Save site</button></p></form></section>{{end}}{{end}}` + conSiteInfo
	livePages["sitelogs"] = `{{define "content"}}{{$d := .Data}}<h1>Site logs</h1>
<p><a href="/site-logs/new{{if $d.Site}}?site={{$d.Site}}{{end}}">Write today's log</a></p>
{{template "sitefilter" $d.Sites}}
{{if $d.Rows}}<table><thead><tr><th>Day</th><th>Site</th><th>By</th><th>State</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td><a href="/site-logs/{{.ID}}">{{.Date}}</a></td><td>{{.Site}}</td><td>{{.Author}}{{if .Mine}} (you){{end}}</td>
  <td><span class="pill {{if eq .Status "saved"}}confirmed{{else}}archived{{end}}">{{.Status}}</span></td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No site logs here yet.</p>{{end}}{{end}}` + conSiteFilter
	livePages["sitelogform"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/site-logs">Site logs</a></div>
<h1>{{if $d.ID}}Site log, {{$d.In.Date}}{{else}}New site log{{end}}</h1>
{{if $d.Saved}}<p class="hint">This log is saved. A change keeps the old text in its history.</p>{{end}}
<form class="record" method="post" action="/site-logs{{if $d.ID}}/{{$d.ID}}{{end}}">
  {{if $d.ID}}<input type="hidden" name="version" value="{{$d.In.Version}}">{{else}}
  <label>Site {{template "siteselect" $d.Sites}}</label>
  <label>Day <input type="date" name="date" required max="{{$d.Today}}" value="{{$d.In.Date}}"></label>{{end}}
  <fieldset class="span2"><legend>Weather</legend>{{range $d.Weather}}<label class="tap"><input type="checkbox" name="weather" value="{{.Value}}"{{if .Selected}} checked{{end}}> {{.Value}}</label> {{end}}</fieldset>
  <label class="span2">Who was on site <textarea name="on_site" rows="2" maxlength="4000">{{$d.In.Text.OnSite}}</textarea></label>
  <label class="span2">Work done <textarea name="work" rows="4" maxlength="4000">{{$d.In.Text.Work}}</textarea></label>
  <label class="span2">Materials delivered or used <textarea name="materials" rows="2" maxlength="4000">{{$d.In.Text.Materials}}</textarea></label>
  <label class="span2">Visitors and inspections <textarea name="visitors" rows="2" maxlength="4000">{{$d.In.Text.Visitors}}</textarea></label>
  <label class="span2">Delays or problems <textarea name="delays" rows="2" maxlength="4000">{{$d.In.Text.Delays}}</textarea></label>
  <label class="span2">Tools for repair, one a line <textarea name="tools" rows="2">{{$d.Tools}}</textarea></label>
  <label class="span2">Plan for tomorrow (shows on the crew board) <textarea name="tomorrow" rows="2" maxlength="4000">{{$d.In.Text.Tomorrow}}</textarea></label>
  <label class="span2">Note for the crew (shows on the crew board) <textarea name="crew_note" rows="2" maxlength="4000">{{$d.In.Text.CrewNote}}</textarea></label>
  <p>{{if not $d.Saved}}<button type="submit" name="save" value="draft" class="quiet">Keep as draft</button> {{end}}<button type="submit" name="save" value="saved">Save log</button></p>
</form>{{end}}` + conSiteSelect
	livePages["sitelog"] = `{{define "content"}}{{$d := .Data}}{{$l := $d.Log}}<div class="crumbs"><a href="/site-logs?site={{$l.SiteID}}">Site logs</a></div>
<h1>{{$d.Site}}, {{$l.Date}}</h1>
<p class="hint">By {{$d.Author}}. {{if eq $l.Status "draft"}}A draft: only its writer sees it.{{else}}Saved.{{end}}{{if $d.Weather}} Weather: {{$d.Weather}}.{{end}}</p>
{{if $d.Mine}}<p><a href="/site-logs/new?site={{$l.SiteID}}">Write another log</a></p>{{end}}
<section class="panel">{{template "logtext" $l.Text}}</section>
{{if $d.Mine}}{{if eq $l.Status "saved"}}<details><summary>Change this log</summary>
<form class="record" method="post" action="/site-logs/{{$l.ID}}"><input type="hidden" name="version" value="{{$l.Version}}">
  {{range $w := $l.Weather}}<input type="hidden" name="weather" value="{{$w}}">{{end}}
  <label class="span2">Who was on site <textarea name="on_site" rows="2" maxlength="4000">{{$l.Text.OnSite}}</textarea></label>
  <label class="span2">Work done <textarea name="work" rows="4" maxlength="4000">{{$l.Text.Work}}</textarea></label>
  <label class="span2">Materials delivered or used <textarea name="materials" rows="2" maxlength="4000">{{$l.Text.Materials}}</textarea></label>
  <label class="span2">Visitors and inspections <textarea name="visitors" rows="2" maxlength="4000">{{$l.Text.Visitors}}</textarea></label>
  <label class="span2">Delays or problems <textarea name="delays" rows="2" maxlength="4000">{{$l.Text.Delays}}</textarea></label>
  <label class="span2">Tools for repair, one a line <textarea name="tools" rows="2">{{range $l.Text.Tools}}{{.}}
{{end}}</textarea></label>
  <label class="span2">Plan for tomorrow <textarea name="tomorrow" rows="2" maxlength="4000">{{$l.Text.Tomorrow}}</textarea></label>
  <label class="span2">Note for the crew <textarea name="crew_note" rows="2" maxlength="4000">{{$l.Text.CrewNote}}</textarea></label>
  <p><button type="submit" name="save" value="saved">Save change</button></p></form></details>{{end}}{{end}}
{{if $d.Revisions}}<section class="panel"><h2>Earlier versions</h2>
{{range $d.Revisions}}<details><summary>Version {{.Version}}, changed by {{.By}}, {{.At}}</summary>{{if .Weather}}<p class="hint">Weather: {{.Weather}}</p>{{end}}{{template "logtext" .Text}}</details>{{end}}
</section>{{end}}{{end}}` + conLogText
	livePages["safety"] = `{{define "content"}}{{$d := .Data}}<h1>Safety checks</h1>
<p><a href="/safety/new{{if $d.Site}}?site={{$d.Site}}{{end}}">Do today's safety check</a></p>
{{template "sitefilter" $d.Sites}}
{{if $d.Rows}}<table><thead><tr><th>Day</th><th>Site</th><th>By</th><th>Talk</th><th>Hazards</th><th>Incident</th></tr></thead><tbody>
{{range $d.Rows}}<tr><td><a href="/safety/{{.ID}}">{{.Date}}</a></td><td>{{.Site}}</td><td>{{.By}}</td><td>{{if .Talk}}Held{{else}}<span class="hint">No</span>{{end}}</td>
  <td>{{.Hazards}}{{if .Present}} <span class="pill active">{{.Present}} still present</span>{{end}}</td>
  <td>{{.Incident}}{{if .Report}} <span class="pill active">report due</span>{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No safety checks here yet.</p>{{end}}{{end}}` + conSiteFilter
	livePages["safetyform"] = `{{define "content"}}{{$d := .Data}}<div class="crumbs"><a href="/safety">Safety checks</a></div><h1>Daily safety check</h1>
<form class="record" method="post" action="/safety">
  <label>Site {{template "siteselect" $d.Sites}}</label>
  <label>Day <input type="date" name="date" required max="{{$d.Today}}" value="{{$d.In.Date}}"></label>
  <label>Safety talk held <select name="talk"><option value="no">No</option><option value="yes"{{if $d.In.TalkHeld}} selected{{end}}>Yes</option></select></label>
  <label>Topic <input name="talk_topic" maxlength="500" value="{{$d.In.TalkTopic}}"></label>
  <fieldset class="span2"><legend>Hazards found</legend>
  {{range $d.Rows}}<div class="row"><input name="hazard_{{.N}}" list="hazard-kinds" maxlength="80" placeholder="Hazard" value="{{.Kind}}">
    <select name="severity_{{.N}}">{{$sev := .Severity}}{{range $d.Severities}}<option{{if eq . $sev}} selected{{end}}>{{.}}</option>{{end}}</select>
    <input name="action_{{.N}}" maxlength="500" placeholder="What was done about it" value="{{.Action}}"></div>
  {{end}}<datalist id="hazard-kinds">{{range $d.Hazards}}<option value="{{.}}">{{end}}</datalist></fieldset>
  <label>Did anything happen <select name="incident" required>{{range $d.Incidents}}<option value="{{.Value}}"{{if .Selected}} selected{{end}}>{{.Label}}</option>{{end}}</select></label>
  <label class="span2">What happened <textarea name="incident_note" rows="3" maxlength="4000">{{$d.In.IncidentNote}}</textarea></label>
  <p class="hint span2">If anything happened, each person involved files an incident report today.</p>
  <p><button type="submit">File safety check</button></p></form>{{end}}` + conSiteSelect
	livePages["safetycheck"] = `{{define "content"}}{{$d := .Data}}{{$c := $d.Check}}<div class="crumbs"><a href="/safety?site={{$c.SiteID}}">Safety checks</a></div>
<h1>{{$d.Site}}, {{$c.Date}}</h1>
<p class="hint">Filed by {{$d.By}}.</p>
<section class="panel"><dl class="facts"><dt>Safety talk</dt><dd>{{if $c.TalkHeld}}Held{{if $c.Text.TalkTopic}}: {{$c.Text.TalkTopic}}{{end}}{{else}}Not held{{end}}</dd>
<dt>Incident</dt><dd>{{$d.Incident}}{{if $c.Text.IncidentNote}}. {{$c.Text.IncidentNote}}{{end}}</dd></dl>
{{if $c.ReportNeeded}}<p class="notice">Each person involved files an incident report today, in Forms.</p>{{end}}</section>
<section class="panel"><h2>Hazards</h2>
{{if $d.Hazards}}<table><thead><tr><th>Hazard</th><th>Severity</th><th>Action</th><th>State</th><th></th></tr></thead><tbody>
{{range $d.Hazards}}<tr><td>{{.Kind}}</td><td>{{.Severity}}</td><td>{{.Action}}</td>
  <td>{{if eq .Status "present"}}<span class="pill active">present</span>{{else}}cleared by {{.Cleared}}{{end}}</td>
  <td>{{if eq .Status "present"}}<form class="inline" method="post" action="/safety/hazards/{{.ID}}/clear"><input type="hidden" name="check" value="{{$c.ID}}"><button type="submit" class="quiet">Mark cleared</button></form>{{end}}</td></tr>
{{end}}</tbody></table>{{else}}<p class="empty">No hazards found.</p>{{end}}</section>{{end}}`
	livePages["board"] = `{{define "content"}}{{$d := .Data}}<h1>Crew board</h1>
<form class="inline" method="get"><select name="site"><option value="">Every site</option>{{range $d.Sites}}<option value="{{.ID}}"{{if .Selected}} selected{{end}}>{{.Name}}</option>{{end}}</select> <button type="submit" class="quiet">Show</button></form>
<section class="panel"><h2>Hazards still present</h2>
{{if $d.Hazards}}<ul>{{range $d.Hazards}}<li><b>{{.Kind}}</b> ({{.Severity}}) at {{.Site}}, since {{.Since}}{{if .Action}}: {{.Action}}{{end}}
  <form class="inline" method="post" action="/safety/hazards/{{.ID}}/clear"><input type="hidden" name="back" value="board"><input type="hidden" name="site" value="{{$d.Site}}"><button type="submit" class="quiet">Mark cleared</button></form></li>{{end}}</ul>
{{else}}<p class="empty">No hazards present.</p>{{end}}</section>
<section class="panel"><h2>Notes</h2>
{{range $d.Notes}}<div class="note"><p>{{.Text}}</p><p class="hint">{{.By}}, {{.Site}}, {{.At}}{{if $d.Admin}} <form class="inline" method="post" action="/board/notes/{{.ID}}/remove"><input type="hidden" name="filter" value="{{$d.Site}}"><button type="submit" class="quiet">Take down</button></form>{{end}}</p></div>
{{else}}<p class="empty">No notes.</p>{{end}}
<form class="record" method="post" action="/board/notes"><input type="hidden" name="filter" value="{{$d.Site}}">
  <label>Site <select name="site" required><option value="">Pick a site</option>{{range $d.Sites}}<option value="{{.ID}}"{{if .Selected}} selected{{end}}>{{.Name}}</option>{{end}}</select></label>
  <label class="span2">Note <textarea name="text" rows="2" maxlength="1000" required></textarea></label>
  <p><button type="submit">Post note</button></p></form></section>
<section class="panel"><h2>From the site logs</h2>
{{if $d.Logs}}{{range $d.Logs}}<div class="note"><p class="hint"><a href="/site-logs/{{.ID}}">{{.Site}}, {{.Date}}</a>, {{.Author}}</p>
{{if .Tomorrow}}<p><b>Tomorrow:</b> {{.Tomorrow}}</p>{{end}}{{if .CrewNote}}<p><b>Note:</b> {{.CrewNote}}</p>{{end}}</div>{{end}}
{{else}}<p class="empty">Nothing from the last two weeks of logs.</p>{{end}}</section>{{end}}`
}

const conSiteInfo = `{{define "siteinfo"}}<label class="span2">Site address <input name="address" maxlength="500" value="{{.Address}}"></label>
  <label>GPS <input name="gps" maxlength="500" value="{{.GPS}}"></label>
  <label>Cell coverage <input name="cell" maxlength="500" value="{{.Cell}}"></label>
  <label>Nearest hospital <input name="hospital" maxlength="500" value="{{.Hospital}}"></label>
  <label>Hospital phone <input name="hospital_phone" maxlength="500" value="{{.HospitalPhone}}"></label>
  <label class="span2">Hospital address <input name="hospital_address" maxlength="500" value="{{.HospitalAddress}}"></label>
  <label class="span2">Notes <textarea name="notes" rows="2" maxlength="4000">{{.Notes}}</textarea></label>{{end}}`

const conLogText = `{{define "logtext"}}<dl class="facts">{{if .OnSite}}<dt>On site</dt><dd>{{.OnSite}}</dd>{{end}}
{{if .Work}}<dt>Work done</dt><dd>{{.Work}}</dd>{{end}}
{{if .Materials}}<dt>Materials</dt><dd>{{.Materials}}</dd>{{end}}
{{if .Visitors}}<dt>Visitors</dt><dd>{{.Visitors}}</dd>{{end}}
{{if .Delays}}<dt>Delays</dt><dd>{{.Delays}}</dd>{{end}}
{{if .Tools}}<dt>Tools for repair</dt><dd><ul>{{range .Tools}}<li>{{.}}</li>{{end}}</ul></dd>{{end}}
{{if .Tomorrow}}<dt>Tomorrow</dt><dd>{{.Tomorrow}}</dd>{{end}}
{{if .CrewNote}}<dt>Crew note</dt><dd>{{.CrewNote}}</dd>{{end}}</dl>{{end}}`
