// Ctrl+\ hides or shows the sidebar (Settings, Appearance, Layout): it
// presses whichever of the two buttons is on screen. Nothing here leaves the
// window's own origin.
(function () {
  "use strict";
  document.addEventListener("keydown", function (e) {
    if (!e.ctrlKey || e.key !== "\\") { return; }
    var buttons = document.querySelectorAll("form.side-toggle button, form.side-show button");
    for (var i = 0; i < buttons.length; i++) {
      if (buttons[i].offsetParent !== null) {
        e.preventDefault();
        buttons[i].click();
        return;
      }
    }
  });
})();
