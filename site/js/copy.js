// A "copy" button on the blocks you are meant to type. Printed output and
// files shown for reading get none.
(function () {
  "use strict";
  function legacy(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = document.execCommand("copy"); } catch (e) { /* refused */ }
    document.body.removeChild(ta);
    return ok;
  }
  document.querySelectorAll("pre.sh, pre.ask").forEach(function (pre) {
    var code = pre.querySelector("code");
    if (!code) return;
    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "copy";
    btn.textContent = "Copy";
    function said(ok) {
      btn.textContent = ok ? "Copied" : "Select and copy";
      setTimeout(function () { btn.textContent = "Copy"; }, 1500);
    }
    btn.addEventListener("click", function () {
      var text = code.textContent.replace(/\n$/, "");
      if (navigator.clipboard && window.isSecureContext) {
        navigator.clipboard.writeText(text).then(function () { said(true); }, function () { said(legacy(text)); });
      } else {
        said(legacy(text));
      }
    });
    pre.appendChild(btn);
  });
})();
