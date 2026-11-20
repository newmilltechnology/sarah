// Bedstone field pages: shows times in the phone's own zone and sends a
// photo or video to the job through the core's field upload route. Same
// origin only; nothing is stored on the phone.
"use strict";

(function () {
  var uploads = "/portal/field/uploads";
  var types = ["image/jpeg", "image/png", "image/heic", "video/mp4", "video/quicktime"];

  document.querySelectorAll("time[datetime]").forEach(function (t) {
    var d = new Date(t.getAttribute("datetime"));
    if (!isNaN(d)) {
      t.textContent = d.toLocaleString([], { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
    }
  });

  var form = document.getElementById("media");
  if (!form) {
    return;
  }
  var status = document.getElementById("media-status");
  var button = form.querySelector("button");
  function say(s) { status.hidden = false; status.textContent = s; }

  // Each call is same-origin; a signed-out session comes back as a
  // redirect to the sign-in page, which is not JSON.
  async function call(method, path, body, json) {
    var opts = { method: method, credentials: "same-origin", redirect: "manual", headers: {} };
    if (json) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    } else if (body !== undefined) {
      opts.headers["Content-Type"] = "application/octet-stream";
      opts.body = body;
    }
    var res = await fetch(path, opts);
    if (res.type === "opaqueredirect" || res.status === 303 || res.status === 401) {
      throw new Error("signed out");
    }
    if (!res.ok) {
      throw new Error("status " + res.status);
    }
    return res.status === 204 ? null : res.json();
  }

  function where() {
    return new Promise(function (resolve) {
      if (!navigator.geolocation) {
        resolve(null);
        return;
      }
      navigator.geolocation.getCurrentPosition(function (p) {
        resolve({ latitude: p.coords.latitude, longitude: p.coords.longitude, accuracy_m: p.coords.accuracy });
      }, function () { resolve(null); }, { enableHighAccuracy: true, timeout: 15000, maximumAge: 0 });
    });
  }

  async function sha256(file) {
    var d = await crypto.subtle.digest("SHA-256", await file.arrayBuffer());
    return Array.from(new Uint8Array(d)).map(function (b) { return b.toString(16).padStart(2, "0"); }).join("");
  }

  async function send(file) {
    if (types.indexOf(file.type) < 0) {
      say("That file type can't be sent. Use a photo or a video from the camera.");
      return;
    }
    say("Getting the phone's location...");
    var loc = await where();
    var body = { kind: file.type.indexOf("video/") === 0 ? "video" : "photo", phase: form.phase.value };
    if (loc) {
      body.latitude = loc.latitude;
      body.longitude = loc.longitude;
      body.accuracy_m = loc.accuracy_m;
    }
    var m = await call("POST", location.pathname.replace(/\/$/, "") + "/media", body, true);
    say("Preparing the file...");
    var sum = await sha256(file);
    var up = await call("POST", uploads, { module: m.module, kind: m.upload_kind, ref: m.id, content_type: file.type, size: file.size, sha256: sum }, true);
    var n = Math.ceil(file.size / up.chunk_bytes) || 1;
    for (var i = 0; i < n; i++) {
      say("Sending " + (i + 1) + " of " + n + "...");
      var part = file.slice(i * up.chunk_bytes, (i + 1) * up.chunk_bytes);
      for (var tries = 0; ; tries++) {
        try {
          await call("PUT", uploads + "/" + up.id + "/chunks/" + i, part, false);
          break;
        } catch (e) {
          if (tries >= 2 || e.message === "signed out") {
            throw e;
          }
        }
      }
    }
    await call("POST", uploads + "/" + up.id + "/finish", undefined, false);
    say(loc ? "Sent, with location." : "Sent, without location.");
    location.reload();
  }

  form.addEventListener("submit", function (ev) {
    ev.preventDefault();
    var file = form.file.files[0];
    if (!file) {
      return;
    }
    button.disabled = true;
    send(file).catch(function (e) {
      say(e.message === "signed out" ? "You were signed out. Sign in again, then resend." : "The file didn't send. Check the signal and try again.");
    }).finally(function () { button.disabled = false; });
  });
})();
