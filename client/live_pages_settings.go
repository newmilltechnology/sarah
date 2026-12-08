package main

func init() {
	livePages["settings"] = `{{define "content"}}{{$d := .Data}}<h1>Settings</h1>
<section class="panel settings-block">
  <h2>Appearance</h2>
  <form class="inline" method="post" action="/settings/theme">
    {{range $d.Themes}}<label class="check"><input type="radio" name="theme" value="{{.}}"{{if eq . $d.Theme}} checked{{end}}> {{if eq . "system"}}Follow Windows{{else if eq . "dark"}}Dark{{else}}Light{{end}}</label>{{end}}
    <button type="submit">Save</button>
  </form>
  <h3>Skin</h3>
  <form class="skins" method="post" action="/settings/skin">
    {{range $d.Skins}}<label class="skin-option"><input type="radio" name="skin" value="{{.Key}}"{{if eq .Key $d.Skin}} checked{{end}}> <span class="swatch sw-{{.Key}}"></span> <b>{{.Name}}</b> <span class="hint">{{.Note}}</span></label>
    {{end}}<button type="submit">Save skin</button>
  </form>
  <h3>Layout</h3>
  <form class="inline" method="post" action="/settings/layout">
    {{range $d.NavOpts}}<label class="check"><input type="radio" name="nav" value="{{.Value}}"{{if eq .Value $d.Layout.Nav}} checked{{end}}> {{.Label}}</label>{{end}}
    <span class="hint">|</span>
    {{range $d.DensOpts}}<label class="check"><input type="radio" name="density" value="{{.Value}}"{{if eq .Value $d.Layout.Density}} checked{{end}}> {{.Label}}</label>{{end}}
    <span class="hint">|</span>
    {{range $d.WidthOpts}}<label class="check"><input type="radio" name="width" value="{{.Value}}"{{if eq .Value $d.Layout.Width}} checked{{end}}> {{.Label}}</label>{{end}}
    <span class="hint">|</span>
    {{range $d.RecOpts}}<label class="check"><input type="radio" name="records" value="{{.Value}}"{{if eq .Value $d.Layout.Records}} checked{{end}}> {{.Label}}</label>{{end}}
    <button type="submit">Save layout</button>
  </form>
  <p class="hint">Hide or show the menu at any time with Ctrl+\ or the Hide menu button.</p>
  {{if $d.Navs}}<h3>Menu items</h3>
  <table class="switches navorder">
    <tbody>
    {{range $d.Navs}}<tr>
      <td><b>{{.Label}}</b></td>
      <td>{{if .Hidden}}<span class="pill archived">hidden</span>{{else}}<span class="pill active">shown</span>{{end}}</td>
      <td>{{if not .First}}<form class="inline" method="post" action="/settings/layout"><input type="hidden" name="key" value="{{.Key}}"><button type="submit" name="move" value="up" class="quiet">Up</button></form>{{end}}{{if not .Last}}<form class="inline" method="post" action="/settings/layout"><input type="hidden" name="key" value="{{.Key}}"><button type="submit" name="move" value="down" class="quiet">Down</button></form>{{end}}<form class="inline" method="post" action="/settings/layout"><input type="hidden" name="key" value="{{.Key}}">{{if .Hidden}}<button type="submit" name="show" value="yes" class="quiet">Show</button>{{else}}<button type="submit" name="show" value="no" class="quiet">Hide</button>{{end}}</form></td>
    </tr>{{end}}
    </tbody>
  </table>
  <p class="hint">Settings and Staff always stay in the menu.</p>{{end}}
  <p class="hint">Applies to this computer only.</p>
</section>
<section class="panel settings-block">
  <h2>Your sign-in</h2>
  <p><a href="/keys">Security keys</a>: add or remove the keys you sign in with.</p>
</section>
{{if $d.IsAdmin}}
<section class="panel settings-block">
  <h2>Clinic security</h2>
  {{if $d.SwitchErr}}<p class="error">{{$d.SwitchErr}}</p>{{else}}
  <p class="hint">{{if $d.HIPAA}}This clinic is marked HIPAA-covered: no switch may be turned off.{{else}}This clinic is not marked HIPAA-covered (the core build): every switch can be tried. A clinic build locks what it must.{{end}}</p>
  <table class="switches">
    <thead><tr><th>Setting</th><th>Now</th><th></th></tr></thead>
    <tbody>
    {{range $d.Switches}}<tr>
      <td><b>{{.Label}}</b><br><span class="hint">{{.Help}}</span></td>
      <td>{{if .On}}<span class="pill active">on</span>{{else}}<span class="pill discharged">off</span>{{end}}{{if .Locked}} <span class="pill archived">locked</span>{{end}}</td>
      <td>{{if not .Locked}}<form class="inline" method="post" action="/settings/switch"><input type="hidden" name="name" value="{{.Name}}">{{if .On}}<button type="submit" name="on" value="no" class="quiet">Turn off</button>{{else}}<button type="submit" name="on" value="yes">Turn on</button>{{end}}</form>{{end}}</td>
    </tr>{{end}}
    </tbody>
  </table>
  {{end}}
</section>
{{range $d.Modules}}<section class="panel settings-block">
  <h2>{{.Module}}</h2>
  <table class="switches">
    <tbody>
    {{range .Rows}}<tr>
      <td><b>{{.Label}}</b>{{if .Help}}<br><span class="hint">{{.Help}}</span>{{end}}</td>
      <td>{{if .Locked}}<span class="pill archived">locked</span> {{.Value}}{{else}}<form class="inline" method="post" action="/settings/module">
        <input type="hidden" name="key" value="{{.Key}}"><input type="hidden" name="kind" value="{{.Kind}}">
        {{if eq .Kind "bool"}}<select name="value"><option value="true"{{if eq .Value "true"}} selected{{end}}>on</option><option value="false"{{if eq .Value "false"}} selected{{end}}>off</option></select>
        {{else if eq .Kind "choice"}}{{$v := .Value}}<select name="value">{{range .Choices}}<option value="{{.}}"{{if eq . $v}} selected{{end}}>{{.}}</option>{{end}}</select>
        {{else if eq .Kind "int"}}<input type="number" name="value" value="{{.Value}}" min="{{.Min}}" max="{{.Max}}">
        {{else}}<input name="value" value="{{.Value}}" maxlength="500">{{end}}
        <button type="submit" class="quiet">Save</button></form>{{end}}</td>
    </tr>{{end}}
    </tbody>
  </table>
</section>{{end}}
<section class="panel settings-block">
  <h2>Backup</h2>
  <p><a href="/backup">Backup</a>: the nightly encrypted copy, its folder, and Back up now.</p>
</section>
<section class="panel settings-block">
  <h2>Staff</h2>
  <p><a href="/staff">Staff</a>: add people, reset a lost phone or key, turn access off.</p>
</section>
{{end}}{{end}}`

	livePages["staff"] = `{{define "content"}}{{$d := .Data}}<h1>Staff</h1>
{{if $d.Code}}<section class="panel setup-code">
  <h2>Setup code{{if $d.For}} for {{$d.For}}{{end}}</h2>
  <p class="code">{{$d.Code.SetupCode}}</p>
  <p class="hint">Give this to them in person. It works once, until {{stamp $d.Code.ExpiresAt}}, and is never shown again. On the sign-in page they choose "First time here?", enter the clinic, their email and this code, scan the QR code with their phone, and choose their own password.</p>
</section>{{end}}
<table>
  <thead><tr><th>Name</th><th>Email</th><th>Role</th><th>Status</th><th>Keys</th><th></th></tr></thead>
  <tbody>
  {{range $d.Staff}}<tr>
    <td class="who">{{.DisplayName}}</td><td>{{.Email}}</td><td>{{.Role}}</td>
    <td>{{if eq .Status "active"}}<span class="pill active">active</span>{{else if eq .Status "disabled"}}<span class="pill archived">off</span>{{else if eq .Status "setup_pending"}}<span class="pill pending">waiting for setup</span>{{else}}<span class="pill discharged">needs a new code</span>{{end}}</td>
    <td>{{.Keys}}</td>
    <td>{{if ne .ID $d.Me}}
      {{if eq .Status "disabled"}}<form class="inline" method="post" action="/staff/{{.ID}}/enable"><button type="submit" class="quiet">Turn access on</button></form>
      {{else}}<form class="inline" method="post" action="/staff/{{.ID}}/disable"><button type="submit" class="quiet">Turn access off</button></form>{{end}}
      {{if eq .Status "active"}}<form class="inline" method="post" action="/staff/{{.ID}}/reset"><input type="hidden" name="name" value="{{.DisplayName}}"><button type="submit" class="quiet">Reset phone or key</button></form>{{end}}
      {{if or (eq .Status "setup_pending") (eq .Status "needs_new_code")}}<form class="inline" method="post" action="/staff/{{.ID}}/invite"><input type="hidden" name="name" value="{{.DisplayName}}"><button type="submit" class="quiet">New setup code</button></form>{{end}}
    {{else}}<span class="hint">you</span>{{end}}</td>
  </tr>{{end}}
  </tbody>
</table>
<h2>Add a staff member</h2>
<form class="record narrow" method="post" action="/staff/add">
  <label>Name <input name="display_name" required></label>
  <label>Email <input name="email" type="email" required></label>
  <label>Role <select name="role">{{if eq .Me.Build "property"}}<option value="maintenance_tech">Maintenance tech</option><option value="vendor">Vendor</option>{{else if eq .Me.Build "neutral"}}<option value="front_desk">Front desk</option>{{else if eq .Me.Build "construction"}}<option value="maintenance_tech">Crew</option><option value="front_desk">Office</option>{{else if eq .Me.Build "swimschool"}}<option value="instructor">Instructor</option><option value="front_desk">Front desk</option>{{else}}<option value="clinician">Clinician</option><option value="front_desk">Front desk</option>{{end}}<option value="admin">Admin</option></select></label>
  <button type="submit">Add and make a setup code</button>
</form>{{end}}`

	livePages["enroll"] = `{{define "content"}}{{$d := .Data}}<div class="signin enroll">
  <img class="lockup on-dark" src="/brand/lockup-reverse.svg" alt="New Mill"><img class="lockup on-light" src="/brand/lockup.svg" alt="New Mill">
  <div class="product">Bedstone</div>
  {{if .Error}}<p class="error">{{.Error}}</p>{{end}}
  {{if $d.Done}}
    <p class="hint">You're set up. Sign in with your email, your new password and the code from your phone.</p>
    <p><a class="button" href="/signin">Go to sign-in</a></p>
  {{else if $d.Ticket}}
    <p class="hint"><b>1.</b> On your phone, open an authenticator app (Microsoft Authenticator, Google Authenticator, 1Password) and add an account by scanning this code.</p>
    {{if $d.QR}}<div class="qr">{{$d.QR}}</div>{{end}}
    <p class="hint">Can't scan? Choose "enter a setup key" and type this key (time-based):</p>
    <p class="code">{{$d.SecretGroups}}</p>
    <form method="post" action="/enroll">
      <input type="hidden" name="ticket" value="{{$d.Ticket}}"><input type="hidden" name="secret" value="{{$d.Secret}}"><input type="hidden" name="uri" value="{{$d.URI}}">
      <label for="code"><b>2.</b> The 6-digit code your phone now shows</label>
      <input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6">
      <label for="password"><b>3.</b> Choose your password (at least 12 characters)</label>
      <input id="password" name="password" type="password" autocomplete="new-password">
      <label for="password2">The same password again</label>
      <input id="password2" name="password2" type="password" autocomplete="new-password">
      <button type="submit">Finish setup</button>
    </form>
  {{else}}
    <p class="hint">Set up your sign-in with the setup code your admin gave you.</p>
    <form method="post" action="/enroll">
      <label for="clinic">Clinic</label>
      <input id="clinic" name="clinic" autocomplete="off" value="{{$d.Clinic}}">
      <label for="email">Email</label>
      <input id="email" name="email" type="email" value="{{$d.Email}}">
      <label for="setup_code">Setup code</label>
      <input id="setup_code" name="setup_code" autocomplete="off" placeholder="XXXX-XXXX-XXXX">
      <button type="submit">Continue</button>
    </form>
  {{end}}
  <p class="hint"><a href="/signin">Back to sign-in</a></p>
</div>{{end}}`
}
