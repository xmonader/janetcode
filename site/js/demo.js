// The demonstration on the home page: each button shows another answer.
// Without JavaScript the first one stays, with no buttons.
(function () {
  "use strict";
  var demo = document.getElementById("demo");
  if (!demo) return;
  var steps = demo.querySelectorAll("[data-step]");
  demo.querySelector(".it").setAttribute("aria-live", "polite");
  demo.querySelector(".answers").hidden = false;
  demo.addEventListener("click", function (e) {
    var to = e.target.getAttribute && e.target.getAttribute("data-to");
    if (!to) return;
    steps.forEach(function (s) { s.hidden = s.getAttribute("data-step") !== to; });
    demo.querySelector('[data-step="' + to + '"] button').focus();
  });
})();
