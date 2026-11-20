package main

// The live window's pages. Every page is the layout plus one "content"
// block. html/template escapes every value.

const liveLayout = `{{define "layout"}}<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Bedstone - {{.Title}}</title>
<link rel="stylesheet" href="/ui/workshop.css">
<script src="/ui/key.js" defer></script>
{{if .Me.UserID}}<script src="/ui/session.js" defer></script>{{end}}
</head>
{{if .Me.UserID}}<body>
<aside class="side">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  {{if ne .Me.Build "property"}}
  <a class="nav{{if eq .Nav "clients"}} on{{end}}" href="/">Clients</a>
  <a class="nav{{if eq .Nav "schedule"}} on{{end}}" href="/schedule">Schedule</a>
  <a class="nav{{if eq .Nav "estimates"}} on{{end}}" href="/estimates">Estimates</a>
  <a class="nav{{if eq .Nav "portal"}} on{{end}}" href="/portal">Portal</a>
  {{end}}
  <a class="nav{{if eq .Nav "property"}} on{{end}}" href="/property">Property</a>
  {{if eq .Me.Role "admin"}}<a class="nav{{if eq .Nav "staff"}} on{{end}}" href="/staff">Staff</a>{{end}}
  <a class="nav{{if or (eq .Nav "settings") (eq .Nav "keys") (eq .Nav "backup")}} on{{end}}" href="/settings">Settings</a>
  <span class="side-preview">Signed in as {{.Me.DisplayName}}</span>
  <form class="signout" method="post" action="/signout"><button type="submit">Sign out</button></form>
</aside>
<div class="work">
  <div class="banner">SYNTHETIC DATA - invented, no real person</div>
  <main>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  {{if .Notice}}<p class="notice">{{.Notice}}</p>{{end}}
  {{template "content" .}}
  </main>
</div>
</body>{{else}}<body class="signin-page">
{{template "content" .}}
</body>{{end}}
</html>{{end}}
{{define "clientfields"}}
  <fieldset class="group"><legend>Person</legend>
    <label>Legal name <input name="legal_name" value="{{.LegalName}}" required></label>
    <label>Preferred name <input name="preferred_name" value="{{.PreferredName}}"></label>
    <label>Pronouns <input name="pronouns" value="{{.Pronouns}}"></label>
    <label>Date of birth <input name="date_of_birth" type="date" value="{{.DateOfBirth}}"></label>
  </fieldset>
  <fieldset class="group"><legend>Contact</legend>
    <label>Phone <input name="phone" value="{{.Phone}}"></label>
    <label>Email <input name="email" type="email" value="{{.Email}}"></label>
    <label class="span2">Address <input name="address_line1" value="{{.AddressLine1}}"></label>
    <label class="span2">Address line 2 <input name="address_line2" value="{{.AddressLine2}}"></label>
    <label>City <input name="city" value="{{.City}}"></label>
    <label>Region <input name="region" value="{{.Region}}"></label>
    <label>Postal code <input name="postal_code" value="{{.PostalCode}}"></label>
  </fieldset>
  <fieldset class="group"><legend>Emergency contact</legend>
    <label>Name <input name="emergency_name" value="{{.EmergencyName}}"></label>
    <label>Relationship <input name="emergency_relationship" value="{{.EmergencyRelationship}}"></label>
    <label>Phone <input name="emergency_phone" value="{{.EmergencyPhone}}"></label>
  </fieldset>
  <fieldset class="group"><legend>Reminders</legend>
    <label class="check"><input type="checkbox" name="remind_email"{{range .ReminderChannels}}{{if eq . "email"}} checked{{end}}{{end}}> Email reminders</label>
    <label class="check"><input type="checkbox" name="remind_sms"{{range .ReminderChannels}}{{if eq . "sms"}} checked{{end}}{{end}}> Text reminders</label>
    <label class="check"><input type="checkbox" name="allow_voicemail"{{if .AllowVoicemail}} checked{{end}}> Voicemail allowed</label>
  </fieldset>
{{end}}`

var livePages = map[string]string{
	"signin": `{{define "content"}}<form class="signin" method="post" action="/signin">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  <p class="hint">Sign in to your clinic. Synthetic data only.</p>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  <label for="clinic">Clinic</label>
  <input id="clinic" name="clinic" autocomplete="off" value="{{.Data.Clinic}}">
  <label for="email">Email</label>
  <input id="email" name="email" type="email" autocomplete="username" value="{{.Data.Email}}">
  <label for="password">Password</label>
  <input id="password" name="password" type="password" autocomplete="current-password">
  <button type="submit">Sign in</button>
  <p class="hint"><a href="/enroll">First time here? Set up with your setup code</a></p>
</form>{{end}}`,

	"second": `{{define "content"}}<div class="signin">
  <picture><source media="(prefers-color-scheme: light)" srcset="/brand/lockup.svg"><img class="lockup" src="/brand/lockup-reverse.svg" alt="New Mill"></picture>
  <div class="product">Bedstone</div>
  <p class="hint">Second step: touch your security key, or enter the code from your authenticator app.</p>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  <p class="error" id="key-error" hidden></p>
  <button type="button" id="use-key">Use security key</button>
  <form method="post" action="/signin/code">
    <label for="code">Or the 6-digit code</label>
    <input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6">
    <button type="submit">Continue with code</button>
  </form>
  <form class="signout" method="post" action="/signout"><button type="submit">Start over</button></form>
</div>{{end}}`,

	"message": `{{define "content"}}<p><a href="/">Back to clients</a></p>{{end}}`,

	"clients": `{{define "content"}}<h1>Clients</h1>
<div class="cards">
  <div class="card"><b>{{.Data.Active}}</b>active</div>
  <div class="card"><b>{{.Data.Discharged}}</b>discharged</div>
  <div class="card"><b>{{.Data.Archived}}</b>archived</div>
</div>
{{if .Data.Pending}}<p class="notice">{{.Data.Pending}} care-team change(s) waiting for the audit log. They take effect once recorded.</p>{{end}}
{{if .Data.CanCreate}}<p><a class="button" href="/clients/new">New client</a></p>{{end}}
<table>
  <thead><tr><th>Name</th><th>Date of birth</th><th>Status</th></tr></thead>
  <tbody>
  {{range .Data.Clients}}<tr><td class="name"><a href="/clients/{{.ID}}">{{.FullName}}</a></td><td>{{.DateOfBirth}}</td><td><span class="pill {{.Status}}">{{.Status}}</span></td></tr>
  {{else}}<tr><td colspan="3" class="empty">No clients you may see.</td></tr>{{end}}
  </tbody>
</table>{{end}}`,

	"clientform": `{{define "content"}}<div class="crumbs"><a href="/">Clients</a> / New client</div>
<h1>New client</h1>
<form class="record" method="post" action="/clients/new">
{{template "clientfields" .Data}}
<button type="submit">Save client</button>
</form>{{end}}
`,

	"chart": `{{define "content"}}{{$c := .Data.Client}}{{$d := .Data}}
<div class="crumbs"><a href="/">Clients</a> / {{$c.LegalName}}</div>
<header class="client-head">
  <h1>{{$c.LegalName}}<span class="pill {{$c.Status}}">{{$c.Status}}</span></h1>
  <p class="facts">{{if $c.PreferredName}}Goes by {{$c.PreferredName}}{{end}}{{if $c.Pronouns}} · {{$c.Pronouns}}{{end}}{{if $c.DateOfBirth}} · born {{$c.DateOfBirth}}{{end}}{{if $c.Phone}} · {{$c.Phone}}{{end}}</p>
</header>
<div class="chart">
  <div class="chart-main">
    <section class="panel">
      <h2>Session notes</h2>
      {{if $d.NotesError}}<p class="empty">{{$d.NotesError}}</p>{{else}}
      {{if $d.CanWrite}}<form class="record" method="post" action="/clients/{{$c.ID}}/notes">
        <div class="row"><label>Session date <input type="date" name="session_date" value="{{$d.Today}}"></label></div>
        <label>Note <textarea name="body" rows="8"></textarea></label>
        <button type="submit">Save note</button>
        <span class="hint">A saved note cannot be changed. Correct it with an addendum.</span>
      </form>{{end}}
      {{range $d.Notes}}<article class="note">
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
    <section class="panel">
      <details class="details-panel"{{if not $d.CanWrite}} open{{end}}>
        <summary><h2>Details</h2></summary>
        <form class="record" method="post" action="/clients/{{$c.ID}}/edit">
        {{template "clientfields" $c}}
        {{if $d.CanEdit}}<button type="submit">Save details</button>{{end}}
        </form>
      </details>
    </section>
  </div>
  <aside class="chart-side">
    <section class="panel">
      <h2>Appointments</h2>
      {{if $d.UpcomingErr}}<p class="empty">{{$d.UpcomingErr}}</p>{{end}}
      <ul class="list">{{range $d.Upcoming}}<li><span>{{day .Start}}, {{clock .Start}}</span> <span class="pill {{.Status}}">{{.Status}}</span></li>{{else}}<li class="empty">Nothing in the next 30 days.</li>{{end}}</ul>
      <p><a href="/schedule">Open the schedule</a></p>
    </section>
    <section class="panel">
      <h2>Care team</h2>
      {{if $d.TeamError}}<p class="empty">{{$d.TeamError}}</p>{{end}}
      <ul class="list">
      {{range $d.Team}}<li><span>{{.Name}}{{if .Pending}} <span class="pill pending">waiting for the audit log</span>{{end}}</span>
        {{if $d.IsAdmin}}<form class="inline" method="post" action="/clients/{{$c.ID}}/care-team/end"><input type="hidden" name="member_id" value="{{.ID}}"><button type="submit" class="quiet">Remove</button></form>{{end}}</li>
      {{else}}<li class="empty">No one yet.</li>{{end}}
      </ul>
      {{if $d.IsAdmin}}<form class="stack" method="post" action="/clients/{{$c.ID}}/care-team">
        <select name="clinician_id">{{range $d.Clinicians}}<option value="{{.ID}}">{{.DisplayName}}</option>{{end}}</select>
        <button type="submit">Add to care team</button>
      </form>{{end}}
    </section>
    {{if $d.IsAdmin}}<section class="panel">
      <h2>Status</h2>
      <form class="stack" method="post" action="/clients/{{$c.ID}}/status">
        <select name="status">{{range $s := statuses}}<option value="{{$s}}"{{if eq $s $c.Status}} selected{{end}}>{{$s}}</option>{{end}}</select>
        <button type="submit">Set status</button>
      </form>
    </section>{{end}}
  </aside>
</div>{{end}}`,

	"schedule": `{{define "content"}}{{$d := .Data}}
<h1>Schedule</h1>
<form class="inline" method="get" action="/schedule">
  <a href="/schedule?day={{$d.Prev}}&clinician={{$d.Clinician}}">Previous day</a>
  <input type="date" name="day" value="{{$d.Day}}">
  <select name="clinician"><option value="">Everyone</option>{{range $d.Clinicians}}<option value="{{.ID}}"{{if eq .ID $d.Clinician}} selected{{end}}>{{.DisplayName}}</option>{{end}}</select>
  <button type="submit">Show</button>
  <a href="/schedule?day={{$d.Next}}&clinician={{$d.Clinician}}">Next day</a>
</form>
<h2>{{$d.DayLabel}}</h2>
<table>
  <thead><tr><th>Time</th><th>Client</th><th>Clinician</th><th>Type</th><th>Status</th><th></th></tr></thead>
  <tbody>
  {{range $d.Appointments}}<tr>
    <td class="when">{{clock .Start}} to {{clock .End}}</td><td class="who"><a href="/clients/{{.ClientID}}">{{.Client}}</a></td><td class="who">{{.Clinician}}</td><td>{{.Type}}</td>
    <td><span class="pill {{.Status}}">{{.Status}}</span></td>
    <td>{{if not .Final}}
      {{if and (eq .ClinicianID $.Me.UserID) (or (eq .Status "booked") (eq .Status "confirmed"))}}<form class="inline" method="post" action="/visit/open"><input type="hidden" name="appointment_id" value="{{.ID}}"><button type="submit">Video visit</button></form>{{end}}
      <form class="inline" method="post" action="/appointments/{{.ID}}/move"><input type="hidden" name="day" value="{{$d.Day}}"><input type="hidden" name="back_clinician" value="{{$d.Clinician}}"><input type="date" name="date" value="{{$d.Day}}"><input type="time" name="time" value="{{clock .Start}}"><input type="hidden" name="minutes" value="50"><button type="submit">Move</button></form>
      <form class="inline" method="post" action="/appointments/{{.ID}}/cancel"><input type="hidden" name="day" value="{{$d.Day}}"><input type="hidden" name="back_clinician" value="{{$d.Clinician}}"><button type="submit">Cancel</button></form>
      <form class="inline" method="post" action="/appointments/{{.ID}}/attendance"><input type="hidden" name="day" value="{{$d.Day}}"><input type="hidden" name="back_clinician" value="{{$d.Clinician}}"><button type="submit" name="attended" value="yes">Attended</button><button type="submit" name="attended" value="no">No-show</button></form>
    {{end}}</td>
  </tr>{{else}}<tr><td colspan="6" class="empty">Nothing booked.</td></tr>{{end}}
  {{range $d.Busy}}<tr><td>{{clock .Start}} to {{clock .End}}</td><td colspan="5" class="empty">Busy</td></tr>{{end}}
  </tbody>
</table>
{{if $d.CanBook}}<h2>Book an appointment</h2>
<form class="record" method="post" action="/appointments/book">
  <input type="hidden" name="day" value="{{$d.Day}}"><input type="hidden" name="back_clinician" value="{{$d.Clinician}}">
  <label>Client <select name="client_id">{{range $d.Clients}}<option value="{{.ID}}">{{.Label}}</option>{{end}}</select></label>
  <label>Clinician <select name="clinician_id">{{range $d.Clinicians}}<option value="{{.ID}}"{{if eq .ID $d.Clinician}} selected{{end}}>{{.DisplayName}}</option>{{end}}</select></label>
  <label>Type <select name="type_id">{{range $d.Types}}<option value="{{.ID}}">{{.Name}} ({{.Minutes}} min)</option>{{end}}</select></label>
  <label>Date <input type="date" name="date" value="{{$d.Day}}"></label>
  <label>Time <input type="time" name="time" value="09:00"></label>
  <button type="submit">Book</button>
</form>{{end}}{{end}}`,

	"keys": `{{define "content"}}<h1>Security keys</h1>
<p class="hint">A security key is a second step at sign-in, beside your authenticator app. You may hold up to five.</p>
<p class="error" id="key-error" hidden></p>
<table>
  <thead><tr><th>Name</th><th>Added</th><th>Last used</th><th></th></tr></thead>
  <tbody>
  {{range .Data}}<tr><td>{{.Name}}</td><td>{{stamp .CreatedAt}}</td><td>{{if .LastUsedAt}}{{stampp .LastUsedAt}}{{else}}never{{end}}</td>
    <td><form class="inline" method="post" action="/keys/remove"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">Remove</button></form></td></tr>
  {{else}}<tr><td colspan="4" class="empty">No keys yet.</td></tr>{{end}}
  </tbody>
</table>
<h2>Add a key</h2>
<label for="key-name">Name for this key</label>
<input id="key-name" maxlength="40" value="My key">
<button type="button" id="add-key">Add key</button>{{end}}`,
}

func init() {
	livePages["backup"] = `{{define "content"}}<h1>Backup</h1>
<p class="hint">A sealed copy of the whole database is made every night at 02:00. Only the backup key on the recovery sheet opens it.</p>
{{if .Data.IsDefault}}<p class="error">Copies are going to this computer's own disk. Choose an external drive or a network folder, or a dead disk takes the copies with it.</p>{{end}}
<dl class="details">
  <dt>Folder</dt><dd>{{.Data.Dir}}</dd>
  <dt>Last run</dt><dd>{{if .Data.Last}}{{stamp .Data.Last.At}} - {{if .Data.Last.OK}}made{{else}}FAILED{{end}}{{else}}not since the server started{{end}}</dd>
  <dt>Copies kept</dt><dd>{{len .Data.Copies}} of 14</dd>
</dl>
<form class="inline" method="post" action="/backup"><input type="hidden" name="action" value="now"><button type="submit">Back up now</button></form>
<h2>Backup folder</h2>
<form class="record" method="post" action="/backup">
  <input type="hidden" name="action" value="folder">
  <label>Folder (for example E:\Bedstone backups or \nas\backups\bedstone) <input name="dir" value="{{.Data.Dir}}"></label>
  <button type="submit">Save folder</button>
</form>
<h2>Copies</h2>
<ul class="list">{{range .Data.Copies}}<li>{{.}}</li>{{else}}<li class="empty">No copies yet.</li>{{end}}</ul>{{end}}`
}
