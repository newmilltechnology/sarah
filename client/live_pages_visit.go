//go:build !assembly || m_videovisits

package main

func init() {
	livePages["visit"] = `{{define "content"}}{{$d := .Data}}<link rel="stylesheet" href="/visit/style.css">
<h1>Video visit</h1>
{{if $d.Link}}<div class="visit-link">
  <label for="visit-link">The client's link. Send it to them now: it is shown only this once, and it works once.</label>
  <div class="visit-copy"><input id="visit-link" readonly value="{{$d.Link}}"><button type="button" id="visit-copy">Copy</button></div>
</div>{{end}}
<p id="visit-status" class="notice">Getting your camera ready...</p>
<div class="visit-videos">
  <video id="visit-remote" autoplay playsinline></video>
  <video id="visit-local" autoplay playsinline muted></video>
</div>
<div class="visit-actions">
  <button type="button" id="visit-admit" disabled>Let them in</button>
  <button type="button" id="visit-end">End visit</button>
  <a href="/schedule">Back to the schedule</a>
</div>
<div id="visit" data-id="{{$d.ID}}" data-status="{{$d.Status}}" data-ice="{{$d.ICE}}" hidden></div>
<script src="/visit/visit.js"></script>
{{end}}`
}
