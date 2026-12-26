// Light/dark switch, remembered in localStorage on top of the system's
// preference. The button is hidden in the markup and shown here, so a page
// without JavaScript has no dead control.
(function () {
  "use strict";
  var KEY = "janetcode-theme";
  var root = document.documentElement;
  var btn = document.getElementById("theme-toggle");
  if (!btn) return;
  function current() {
    var t = root.getAttribute("data-theme");
    if (t) return t;
    return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  }
  function label() {
    btn.textContent = current() === "dark" ? "Light theme" : "Dark theme";
  }
  btn.addEventListener("click", function () {
    var next = current() === "dark" ? "light" : "dark";
    root.setAttribute("data-theme", next);
    try { localStorage.setItem(KEY, next); } catch (e) { /* file:// may refuse */ }
    label();
  });
  label();
  btn.hidden = false;
})();
