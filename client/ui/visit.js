// The clinician's side of a video visit, in the Bedstone window. Video and
// audio go straight to the client's browser; the server only passes the
// connection setup. The window reads the server's events for this page and
// hands them over when asked (poll). No library, no inline script, nothing
// stored.
'use strict';
(function () {
  var el = document.getElementById('visit');
  var id = el.getAttribute('data-id');
  var base = '/visit/' + id + '/';
  var ice = [];
  try { ice = JSON.parse(el.getAttribute('data-ice') || '[]'); } catch (e) { ice = []; }
  var statusEl = document.getElementById('visit-status');
  var localEl = document.getElementById('visit-local');
  var remoteEl = document.getElementById('visit-remote');
  var admitEl = document.getElementById('visit-admit');
  var endEl = document.getElementById('visit-end');
  var copyEl = document.getElementById('visit-copy');
  var POLL_MS = 800;
  var pc = null, stream = null, done = false, status = el.getAttribute('data-status');

  function say(text) { statusEl.textContent = text; }

  function post(path, body) {
    return fetch(base + path, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {})
    }).then(function (r) {
      if (!r.ok) { throw new Error('status ' + r.status); }
      return r.status === 204 ? null : r.json();
    });
  }

  function closePeer() {
    if (pc) { pc.close(); pc = null; }
    remoteEl.srcObject = null;
  }

  function finish(text) {
    if (done) { return; }
    done = true;
    say(text);
    closePeer();
    if (stream) { stream.getTracks().forEach(function (t) { t.stop(); }); }
    localEl.srcObject = null;
    admitEl.disabled = true;
    endEl.disabled = true;
  }

  function show(s) {
    status = s;
    admitEl.disabled = s !== 'waiting';
    if (s === 'scheduled') {
      say('Waiting for the client to open their link.');
    } else if (s === 'waiting') {
      say('The client is in the waiting room.');
    } else if (s === 'in_progress') {
      if (!pc) { say('Connecting to the client... If the video does not start, ask them to reload their page.'); }
    } else {
      finish('This visit has ended.');
    }
  }

  // A fresh connection each time the client says it is ready: after it is
  // let in, and again if it reloads its page.
  function offer() {
    if (!stream || done) { return; }
    closePeer();
    pc = new RTCPeerConnection({ iceServers: ice });
    stream.getTracks().forEach(function (t) { pc.addTrack(t, stream); });
    pc.ontrack = function (e) { remoteEl.srcObject = e.streams[0]; say('Connected.'); };
    pc.onicecandidate = function (e) {
      if (e.candidate) { post('signal', { type: 'ice', data: e.candidate.toJSON() }).catch(function () {}); }
    };
    pc.onconnectionstatechange = function () {
      if (pc && pc.connectionState === 'failed') {
        say('The connection to the client dropped. It will come back if they reload their page.');
      }
    };
    pc.createOffer().then(function (o) {
      return pc.setLocalDescription(o);
    }).then(function () {
      return post('signal', { type: 'offer', data: pc.localDescription.toJSON() });
    }).catch(function () { say('The connection could not be set up. Ask the client to reload their page.'); });
  }

  function handle(ev) {
    if (ev.event === 'status') {
      show(ev.data.status);
      return;
    }
    var m = ev.data;
    if (m.type === 'ready') {
      offer();
    } else if (m.type === 'answer' && pc) {
      pc.setRemoteDescription(m.data).catch(function () { say('The connection could not be set up.'); });
    } else if (m.type === 'ice' && pc) {
      pc.addIceCandidate(m.data).catch(function () {});
    } else if (m.type === 'bye') {
      closePeer();
      say('The client left the call. They can come back from the same page, or you can end the visit.');
    }
  }

  function poll() {
    if (done) { return; }
    fetch(base + 'poll', { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (!r.ok) { throw new Error('status ' + r.status); }
      return r.json();
    }).then(function (j) {
      (j.events || []).forEach(handle);
      if (j.lost && !done) {
        finish('The window lost touch with this visit. Open it again from the schedule.');
        return;
      }
      setTimeout(poll, POLL_MS);
    }, function () {
      setTimeout(poll, POLL_MS * 3);
    });
  }

  admitEl.addEventListener('click', function () {
    admitEl.disabled = true;
    post('admit').then(function (j) { show(j.status); }, function () {
      admitEl.disabled = false;
      say('The client could not be let in. Try again.');
    });
  });

  endEl.addEventListener('click', function () {
    post('signal', { type: 'bye' }).catch(function () {});
    post('end').then(function () { finish('You ended the visit.'); }, function () {
      say('The visit could not be ended. Try again.');
    });
  });

  if (copyEl) {
    copyEl.addEventListener('click', function () {
      var input = document.getElementById('visit-link');
      input.select();
      var ok = function () { copyEl.textContent = 'Copied'; };
      var fallback = function () {
        try { document.execCommand('copy'); ok(); } catch (e) { copyEl.textContent = 'Select and copy'; }
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(input.value).then(ok, fallback);
      } else {
        fallback();
      }
    });
  }

  navigator.mediaDevices.getUserMedia({ video: true, audio: true }).then(function (s) {
    stream = s;
    localEl.srcObject = s;
    show(status);
    poll();
  }, function () {
    say('Bedstone cannot use the camera or microphone. Check that no other app holds them, then open the visit again.');
    poll();
  });
})();
