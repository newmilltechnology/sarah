//go:build !assembly || m_estimates

package main

// The Estimates pages' templates, and their few styles (served at
// /estimates/style.css, since the window allows no inline styles).

const estimatesCSS = `.doc-frame { width: 100%; height: 78vh; border: 1px solid var(--nm-line); background: #fff; }
.est-lines td { padding: 4px 6px; }
.est-lines select, .est-lines input { width: 100%; }
.est-lines input.units { width: 4em; }
.est-actions { margin: 0.5rem 0 1.25rem; }
`

func init() {
	livePages["estimates_due"] = `{{define "content"}}{{$d := .Data}}<link rel="stylesheet" href="/estimates/style.css">
<h1>Good Faith Estimates</h1>
<p class="est-actions"><a href="/estimates/billing">Fee schedule and billing setup</a></p>
<p class="hint">Self-pay clients booked in the next 31 days who still need an estimate. The law sets the deadline: 1 business day after booking for a visit 3 to 9 business days out, 3 business days for a visit 10 or more out.{{if $d.Overdue}} <b>{{$d.Overdue}} overdue.</b>{{end}}</p>
{{if $d.Rows}}<table>
  <thead><tr><th>Client</th><th>Visit</th><th>Type</th><th>Booked</th><th>Estimate due by</th><th></th></tr></thead>
  <tbody>
  {{range $d.Rows}}<tr>
    <td class="name"><a href="/estimates/client/{{.ClientID}}?date={{.ServiceOn}}">{{.Client}}</a></td>
    <td>{{.ServiceOn}}</td><td>{{.Type}}</td><td>{{.BookedOn}}</td>
    <td>{{.DueBy}} {{if .Overdue}}<span class="pill discharged">overdue</span>{{end}}</td>
    <td><a href="/estimates/client/{{.ClientID}}?date={{.ServiceOn}}">Write estimate</a></td>
  </tr>{{end}}
  </tbody>
</table>{{else}}<p>Nothing due. Every self-pay booking in the next 31 days has an estimate, or the due list is turned off in Settings.</p>{{end}}
{{end}}`

	livePages["estimates_client"] = `{{define "content"}}{{$d := .Data}}<link rel="stylesheet" href="/estimates/style.css">
<h1>Estimates and superbills: {{$d.ClientName}}</h1>
<p class="est-actions"><a href="/clients/{{$d.ClientID}}">Back to the client</a> · <a href="/estimates">Estimates due</a></p>
<section class="panel">
  <h2>Payment</h2>
  <form class="inline" method="post" action="/estimates/client/{{$d.ClientID}}/selfpay">
    <label class="check"><input type="radio" name="self_pay" value="yes"{{if $d.SelfPay}} checked{{end}}> Self-pay, or not using insurance for this care</label>
    <label class="check"><input type="radio" name="self_pay" value="no"{{if not $d.SelfPay}} checked{{end}}> Using insurance</label>
    <button type="submit" class="quiet">Save</button>
  </form>
  {{if not $d.SelfPaySet}}{{if $d.SelfPay}}<p class="hint">Nobody has said yet, so the client counts as self-pay and needs an estimate.</p>{{else}}<p class="hint">Nobody has said yet. Claims will be filed for this client, so they count as insured and need no estimate. Choose self-pay if they are not using their insurance for this care.</p>{{end}}{{end}}
</section>
<h2>Estimates</h2>
{{if $d.Estimates}}<table>
  <thead><tr><th>Issued</th><th>Service</th><th>Total</th><th>Status</th><th></th></tr></thead>
  <tbody>
  {{range $d.Estimates}}<tr>
    <td>{{.Issued}}</td><td>{{.PrimaryService}}</td><td>{{.Total}}</td>
    <td><span class="pill {{if eq .Status "issued"}}active{{else}}archived{{end}}">{{.Status}}</span></td>
    <td><a href="/estimates/view/estimate/{{.ID}}?client={{$d.ClientID}}">Open</a>{{if eq .Status "issued"}} · <a href="/estimates/client/{{$d.ClientID}}?replace={{.ID}}&amp;date={{.ScheduledOn}}">Replace</a>{{end}}</td>
  </tr>{{end}}
  </tbody>
</table>{{else}}<p class="hint">No estimates yet.</p>{{end}}
{{if not $d.Fees}}<p class="error">The fee schedule is empty. Add services in <a href="/estimates/billing">billing setup</a> first.</p>{{else}}
<h2>{{if $d.Supersedes}}Replace the estimate{{else}}New estimate{{end}}</h2>
<form class="record" method="post" action="/estimates/client/{{$d.ClientID}}/estimate">
  {{if $d.Supersedes}}<input type="hidden" name="supersedes_id" value="{{$d.Supersedes}}"><p class="hint">The new estimate replaces the old one, which stays on file.</p>{{end}}
  <fieldset class="group"><legend>The care</legend>
    <label class="span2">Primary service <input name="primary_service" required placeholder="Weekly individual therapy"></label>
    <label>First visit <input name="scheduled_on" type="date" value="{{$d.ScheduledOn}}"></label>
    <label>Give it on <select name="delivery"><option value="paper">Paper</option><option value="electronic">Electronic</option></select></label>
    {{if $d.CanDiagnose}}<label class="span2">Diagnosis codes, if known <input name="diagnoses" placeholder="F41.1, F32.1"></label>{{end}}
  </fieldset>
  <fieldset class="group"><legend>Recurring care (up to 12 months)</legend>
    <label>How often <select name="every"><option value="">Not recurring</option><option value="week">Every week</option><option value="two_weeks">Every two weeks</option><option value="month">Every month</option></select></label>
    <label>Visits <input name="count" type="number" min="1" max="60"></label>
    <label>From <input name="from" type="date"></label>
    <label>To <input name="to" type="date"></label>
  </fieldset>
  {{template "estlines" $d}}
  <button type="submit">Issue estimate</button>
</form>
{{if $d.CanSuperbill}}
<h2>Superbills</h2>
{{if $d.Superbills}}<table>
  <thead><tr><th>Issued</th><th>Covers</th><th>Charged</th><th>Paid</th><th></th></tr></thead>
  <tbody>
  {{range $d.Superbills}}<tr><td>{{.Issued}}</td><td>{{.PeriodFrom}} to {{.PeriodTo}}</td><td>{{.Total}}</td><td>{{.Paid}}</td>
    <td><a href="/estimates/view/superbill/{{.ID}}?client={{$d.ClientID}}">Open</a></td></tr>{{end}}
  </tbody>
</table>{{else}}<p class="hint">No superbills yet.</p>{{end}}
<h2>New superbill</h2>
<form class="record" method="post" action="/estimates/client/{{$d.ClientID}}/superbill">
  <fieldset class="group"><legend>Period</legend>
    <label>From <input name="period_from" type="date" required></label>
    <label>To <input name="period_to" type="date" required></label>
    <label class="span2">Diagnosis codes <input name="diagnoses" required placeholder="F41.1"></label>
  </fieldset>
  {{template "estlines" $d}}
  <button type="submit">Issue superbill</button>
</form>{{end}}{{end}}
{{end}}
{{define "estlines"}}{{$d := .}}<table class="est-lines">
    <thead><tr><th>Service</th><th>Date</th><th>Units</th><th>Clinician</th>{{if $d.CanSuperbill}}<th>Paid ($)</th>{{end}}</tr></thead>
    <tbody>
    {{range $d.Lines}}{{$l := .}}<tr>
      <td><select name="line{{.N}}_fee"><option value="">(none)</option>{{range $d.Fees}}<option value="{{.ID}}"{{if eq .ID $l.Fee}} selected{{end}}>{{.Label}}</option>{{end}}</select></td>
      <td><input name="line{{.N}}_date" type="date" value="{{.Date}}"></td>
      <td><input class="units" name="line{{.N}}_units" type="number" min="1" max="99" value="{{.Units}}"></td>
      <td><select name="line{{.N}}_clinician">{{range $d.Clinicians}}<option value="{{.ID}}"{{if eq .ID $l.Clinician}} selected{{end}}>{{.DisplayName}}</option>{{end}}</select></td>
      {{if $d.CanSuperbill}}<td><input name="line{{.N}}_paid" inputmode="decimal" placeholder="0.00"></td>{{end}}
    </tr>{{end}}
    </tbody>
  </table>{{end}}`

	livePages["estimates_doc"] = `{{define "content"}}{{$d := .Data}}<link rel="stylesheet" href="/estimates/style.css">
<h1>{{.Title}}</h1>
<p class="est-actions">{{if $d.ClientID}}<a href="/estimates/client/{{$d.ClientID}}">Back</a> · {{end}}<span class="hint">Exactly as issued. To print, right-click the document and choose Print.</span></p>
<iframe class="doc-frame" sandbox="" src="/estimates/doc/{{$d.Kind}}/{{$d.ID}}" title="{{.Title}}"></iframe>
{{end}}`

	livePages["estimates_billing"] = `{{define "content"}}{{$d := .Data}}<link rel="stylesheet" href="/estimates/style.css">
<h1>Fee schedule and billing setup</h1>
<p class="est-actions"><a href="/estimates">Estimates due</a></p>
<h2>Fee schedule</h2>
<p class="hint">The self-pay price of each service. Estimates and superbills take their prices from here.</p>
{{if $d.Fees}}<table>
  <thead><tr><th>Code</th><th>Service</th><th>Appointment type</th><th>Price</th><th>Units</th><th></th></tr></thead>
  <tbody>
  {{range $d.Fees}}<tr>
    <td>{{.Code}}</td><td>{{.Label}}</td><td>{{.Type}}</td><td>{{.Price}}</td><td>{{.DefaultUnits}}</td>
    <td>{{if .Active}}<span class="pill active">active</span>{{else}}<span class="pill archived">retired</span>{{end}}
    {{if $d.IsAdmin}}{{if .Active}}<form class="inline" method="post" action="/estimates/billing/fee">
      <input type="hidden" name="id" value="{{.ID}}"><input type="hidden" name="appointment_type_id" value="{{.AppointmentTypeID}}">
      <input type="hidden" name="code" value="{{.Code}}"><input type="hidden" name="label" value="{{.Label}}">
      <input type="hidden" name="price" value="{{.Price}}"><input type="hidden" name="units" value="{{.DefaultUnits}}">
      <button type="submit" name="active" value="no" class="quiet">Retire</button></form>{{end}}{{end}}</td>
  </tr>{{end}}
  </tbody>
</table>{{else}}<p class="hint">No services yet.</p>{{end}}
{{if $d.IsAdmin}}
<form class="record narrow" method="post" action="/estimates/billing/fee">
  <label>Code (CPT) <input name="code" required placeholder="90837"></label>
  <label>Service <input name="label" required placeholder="Individual therapy, 53+ minutes"></label>
  <label>Appointment type <select name="appointment_type_id"><option value="">(none)</option>{{range $d.Types}}<option value="{{.ID}}">{{.Name}}</option>{{end}}</select></label>
  <label>Price ($) <input name="price" required inputmode="decimal" placeholder="170.00"></label>
  <label>Units <input name="units" type="number" min="1" max="99" value="1"></label>
  <button type="submit">Add service</button>
</form>
<h2>Clinic billing details</h2>
<p class="hint">Printed on every estimate and superbill.{{if $d.IdentitySet}} The tax ID shows only its last four digits; leave it as it is to keep it.{{end}}</p>
<form class="record" method="post" action="/estimates/billing/identity">
  <fieldset class="group"><legend>Practice</legend>
    <label class="span2">Legal name <input name="legal_name" value="{{$d.Identity.LegalName}}" required></label>
    <label>NPI <input name="npi" value="{{$d.Identity.NPI}}" required inputmode="numeric" maxlength="10"></label>
    <label>Tax ID (EIN) <input name="tin" value="{{$d.Identity.TIN}}" autocomplete="off" maxlength="10"></label>
    <label>Phone <input name="phone" value="{{$d.Identity.Phone}}"></label>
    <label>Place of service <select name="default_pos">{{$p := $d.Identity.DefaultPOS}}<option value="11"{{if eq $p "11"}} selected{{end}}>11 Office</option><option value="10"{{if eq $p "10"}} selected{{end}}>10 Telehealth, client's home</option><option value="02"{{if eq $p "02"}} selected{{end}}>02 Telehealth, elsewhere</option></select></label>
  </fieldset>
  <fieldset class="group"><legend>Address</legend>
    <label class="span2">Address <input name="address_line1" value="{{$d.Identity.AddressLine1}}" required></label>
    <label class="span2">Address line 2 <input name="address_line2" value="{{$d.Identity.AddressLine2}}"></label>
    <label>City <input name="city" value="{{$d.Identity.City}}" required></label>
    <label>State <input name="state" value="{{$d.Identity.State}}" required maxlength="2"></label>
    <label>ZIP <input name="postal" value="{{$d.Identity.Postal}}" required></label>
  </fieldset>
  <button type="submit">Save billing details</button>
</form>{{end}}
<h2>Clinician billing details</h2>
{{range $d.Clinicians}}<form class="record narrow" method="post" action="/estimates/billing/clinician">
  <input type="hidden" name="user_id" value="{{.UserID}}">
  <h3>{{.Name}} {{if not .Set}}<span class="pill pending">not set</span>{{end}}</h3>
  <label>NPI <input name="npi" value="{{.NPI}}" required inputmode="numeric" maxlength="10"></label>
  <label>Licence type <input name="licence_type" value="{{.LicenceType}}" placeholder="LMFT"></label>
  <label>Licence state <input name="licence_state" value="{{.LicenceState}}" maxlength="2"></label>
  <label>Taxonomy (optional) <input name="taxonomy" value="{{.Taxonomy}}"></label>
  <button type="submit" class="quiet">Save</button>
</form>{{else}}<p class="hint">No clinicians to set up.</p>{{end}}
{{end}}`
}
