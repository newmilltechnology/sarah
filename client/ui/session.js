// Locks the Bedstone window by itself (Nicky, 2026-11-20): every few
// seconds it asks the window whether the sign-in has ended (no activity
// for 14 minutes, the sign-in's 12-hour limit, or the server ending it).
// When it has, the page is wiped at once and the sign-in page loads: no
// client information stays on screen, and no click is needed. Keys,
// clicks and scrolling tell the window, at most once a minute, that
// someone is working. Nothing here leaves the window's own origin.
(function () {
  "use strict";

  var POLL_MS = 5000;
  var ACTIVE_MS = 60000;
  var lastSent = 0;
  var locked = false;

  function wipeAndLeave() {
    if (locked) { return; }
    locked = true;
    document.documentElement.innerHTML = "";
    window.location.replace("/signin?locked=1");
  }

  function ask(method) {
    return fetch("/session/state", { method: method, credentials: "same-origin", cache: "no-store" })
      .then(function (r) { return r.json(); })
      .then(function (j) { if (j && j.locked) { wipeAndLeave(); } })
      .catch(function () { /* the window is local; try again next tick */ });
  }

  function active() {
    var now = Date.now();
    if (now - lastSent < ACTIVE_MS) { return; }
    lastSent = now;
    ask("POST");
  }

  ["keydown", "mousedown", "wheel", "touchstart"].forEach(function (ev) {
    window.addEventListener(ev, active, { passive: true });
  });
  document.addEventListener("visibilitychange", function () {
    if (!document.hidden) { ask("GET"); }
  });
  setInterval(function () { ask("GET"); }, POLL_MS);
  ask("GET");
})();
