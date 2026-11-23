// The AI suggestion box (window_ai.go). "Copy into form" puts the
// suggestion's text into the owner's own field, as plain text, and marks the
// owner's form so that, when the person saves it there, the window records
// "used", or "edited" if the text was changed first. Nothing here saves
// anything or talks to the server; the owner's form does the saving.
(function () {
  "use strict";
  function hidden(form, name) {
    var el = form.querySelector('input[type="hidden"][name="' + name + '"]');
    if (!el) {
      el = document.createElement("input");
      el.type = "hidden";
      el.name = name;
      form.appendChild(el);
    }
    return el;
  }
  document.addEventListener("click", function (e) {
    var b = e.target && e.target.closest ? e.target.closest("[data-ai-copy]") : null;
    if (!b) {
      return;
    }
    var box = b.closest(".ai-box");
    if (!box) {
      return;
    }
    var copied = [];
    var form = null;
    box.querySelectorAll("[data-ai-value]").forEach(function (v) {
      var target = document.getElementById(v.getAttribute("data-ai-target"));
      if (!target || !("value" in target)) {
        return;
      }
      var text = v.textContent;
      target.value = text;
      copied.push([target, text]);
      form = form || target.form;
    });
    if (!form || copied.length === 0) {
      return;
    }
    hidden(form, "ai_suggestion").value = box.getAttribute("data-ai-id");
    var decision = hidden(form, "ai_decision");
    decision.value = "used";
    if (!form.hasAttribute("data-ai-watch")) {
      form.setAttribute("data-ai-watch", "1");
      form.addEventListener("submit", function () {
        var changed = copied.some(function (c) {
          return c[0].value !== c[1];
        });
        decision.value = changed ? "edited" : "used";
      });
    }
    b.disabled = true;
    b.textContent = "Copied";
  });
})();
