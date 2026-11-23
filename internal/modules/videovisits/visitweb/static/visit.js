// The guest's side of a video visit. Video and audio go straight to the
// host's app; the server only passes the connection setup between them.
// No library, no inline script, nothing stored in the browser but the
// session cookie the server sets.
'use strict';
(function () {
  var base = '/portal/visit/';
  var statusEl = document.getElementById('visit-status');
  var localEl = document.getElementById('visit-local');
  var remoteEl = document.getElementById('visit-remote');
  var leaveEl = document.getElementById('visit-leave');
  var host = statusEl.getAttribute('data-host') || 'host';
  var pc = null, stream = null, events = null, done = false, admitted = false;

  function say(text) { statusEl.textContent = text; }

  function post(path, body) {
    return fetch(base + path, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    }).then(function (r) {
      if (!r.ok) { throw new Error('status ' + r.status); }
      return r.status === 204 ? null : r.json();
    });
  }

  function finish(text) {
    if (done) { return; }
    done = true;
    say(text);
    if (events) { events.close(); }
    if (pc) { pc.close(); }
    if (stream) { stream.getTracks().forEach(function (t) { t.stop(); }); }
    leaveEl.disabled = true;
  }

  function show(status) {
    if (status === 'scheduled' || status === 'waiting') {
      say('You are in the waiting room. Your ' + host + ' will let you in.');
    } else if (status === 'in_progress') {
      if (!admitted) {
        admitted = true;
        say('Connecting to your ' + host + '...');
        post('signal', { type: 'ready' }).catch(function () {});
      }
    } else {
      finish('This visit has ended. You can close this page.');
    }
  }

  function start(info) {
    // The link is used up now; take it out of the address bar.
    history.replaceState(null, '', base);
    return navigator.mediaDevices.getUserMedia({ video: true, audio: true }).then(function (s) {
      stream = s;
      localEl.srcObject = s;
      pc = new RTCPeerConnection({ iceServers: info.iceServers || [] });
      s.getTracks().forEach(function (t) { pc.addTrack(t, s); });
      pc.ontrack = function (e) { remoteEl.srcObject = e.streams[0]; say('Connected.'); };
      pc.onicecandidate = function (e) {
        if (e.candidate) { post('signal', { type: 'ice', data: e.candidate.toJSON() }).catch(function () {}); }
      };
      events = new EventSource(base + 'events');
      events.addEventListener('status', function (e) { show(JSON.parse(e.data).status); });
      events.addEventListener('signal', function (e) {
        var m = JSON.parse(e.data);
        if (m.type === 'offer') {
          if (!admitted) { return; }
          pc.setRemoteDescription(m.data).then(function () {
            return pc.createAnswer();
          }).then(function (a) {
            return pc.setLocalDescription(a);
          }).then(function () {
            return post('signal', { type: 'answer', data: pc.localDescription.toJSON() });
          }).catch(function () { say('The connection could not be set up. Try reloading this page.'); });
        } else if (m.type === 'ice' && admitted) {
          pc.addIceCandidate(m.data).catch(function () {});
        } else if (m.type === 'bye') {
          finish('This visit has ended. You can close this page.');
        }
      });
      say('Getting ready...');
    }, function () {
      say('Please allow this page to use your camera and microphone, then reload it.');
    });
  }

  leaveEl.addEventListener('click', function () {
    post('signal', { type: 'bye' }).catch(function () {});
    finish('You left the visit. You can close this page.');
  });

  var parts = location.pathname.split('/');
  var link = parts[parts.length - 1];
  fetch(base + 'me', { credentials: 'same-origin' }).then(function (r) {
    if (r.ok) { return r.json(); }
    if (!link) { throw new Error('no link'); }
    return post('join', { link: link });
  }).then(start, function () {
    finish('This link has expired or was already used. Please ask your clinic for a new one.');
  });
})();
