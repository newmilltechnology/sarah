// The Portal page's copy button: copies a just-made intake link to the
// clipboard. Same-origin, no packages, nothing stored.
(function () {
  "use strict";
  function wire() {
    var buttons = document.querySelectorAll("button[data-copy]");
    for (var i = 0; i < buttons.length; i++) {
      (function (b) {
        b.addEventListener("click", function () {
          var input = document.getElementById(b.getAttribute("data-copy"));
          if (!input) {
            return;
          }
          input.select();
          var done = function () { b.textContent = "Copied"; };
          var fallback = function () {
            try { document.execCommand("copy"); done(); } catch (e) { b.textContent = "Select and copy"; }
          };
          if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(input.value).then(done, fallback);
          } else {
            fallback();
          }
        });
      })(buttons[i]);
    }
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", wire);
  } else {
    wire();
  }
})();
