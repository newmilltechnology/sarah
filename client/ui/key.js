// Security-key ceremonies for the Bedstone window. The page's own Go
// handler forwards each step to the core server; this script only moves
// bytes between the server's options and navigator.credentials. It sends
// nothing anywhere but the window's own origin.
(function () {
  "use strict";

  function fromB64url(s) {
    s = s.replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) { s += "="; }
    var bin = atob(s), out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) { out[i] = bin.charCodeAt(i); }
    return out.buffer;
  }

  function toB64url(buf) {
    var bytes = new Uint8Array(buf), bin = "";
    for (var i = 0; i < bytes.length; i++) { bin += String.fromCharCode(bytes[i]); }
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function showError(text) {
    var el = document.getElementById("key-error");
    if (el) { el.textContent = text; el.hidden = false; }
  }

  function post(path, body) {
    return fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body === undefined ? "{}" : JSON.stringify(body),
      credentials: "same-origin"
    }).then(function (r) {
      return r.json().then(function (j) {
        if (!r.ok) {
          var e = new Error(j && j.error ? j.error : "The key step failed.");
          e.next = j && j.next;
          throw e;
        }
        return j;
      });
    });
  }

  function decodeDescriptors(list) {
    return (list || []).map(function (c) {
      return { type: c.type, id: fromB64url(c.id), transports: c.transports };
    });
  }

  function signIn() {
    post("/signin/key/begin").then(function (opts) {
      var pk = opts.publicKey;
      pk.challenge = fromB64url(pk.challenge);
      pk.allowCredentials = decodeDescriptors(pk.allowCredentials);
      return navigator.credentials.get({ publicKey: pk });
    }).then(function (cred) {
      return post("/signin/key/finish", {
        id: cred.id,
        rawId: toB64url(cred.rawId),
        type: cred.type,
        response: {
          clientDataJSON: toB64url(cred.response.clientDataJSON),
          authenticatorData: toB64url(cred.response.authenticatorData),
          signature: toB64url(cred.response.signature),
          userHandle: cred.response.userHandle ? toB64url(cred.response.userHandle) : null
        }
      });
    }).then(function (j) {
      window.location.assign(j.next || "/");
    }).catch(function (e) {
      showError(e && e.message ? e.message : "The key step failed.");
      if (e && e.next) { setTimeout(function () { window.location.assign(e.next); }, 3000); }
    });
  }

  function addKey() {
    var nameEl = document.getElementById("key-name");
    var name = nameEl ? nameEl.value : "My key";
    post("/keys/begin").then(function (opts) {
      var pk = opts.publicKey;
      pk.challenge = fromB64url(pk.challenge);
      pk.user.id = fromB64url(pk.user.id);
      pk.excludeCredentials = decodeDescriptors(pk.excludeCredentials);
      return navigator.credentials.create({ publicKey: pk });
    }).then(function (cred) {
      return post("/keys/finish", {
        name: name,
        credential: {
          id: cred.id,
          rawId: toB64url(cred.rawId),
          type: cred.type,
          response: {
            clientDataJSON: toB64url(cred.response.clientDataJSON),
            attestationObject: toB64url(cred.response.attestationObject),
            transports: cred.response.getTransports ? cred.response.getTransports() : []
          }
        }
      });
    }).then(function (j) {
      window.location.assign(j.next || "/keys");
    }).catch(function (e) {
      showError(e && e.message ? e.message : "Adding the key failed.");
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    var use = document.getElementById("use-key");
    if (use) { use.addEventListener("click", signIn); }
    var add = document.getElementById("add-key");
    if (add) { add.addEventListener("click", addKey); }
  });
})();
