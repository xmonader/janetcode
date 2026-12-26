// A filter box above the reference tables. It is created here, so without
// JavaScript there is no box and every row is simply shown.
(function () {
  "use strict";
  var tables = document.querySelectorAll("main table");
  if (!tables.length) return;
  var label = document.createElement("label");
  label.className = "filter";
  label.textContent = "Filter these tables";
  var input = document.createElement("input");
  input.type = "search";
  label.appendChild(input);
  var status = document.createElement("p");
  status.className = "sr-only";
  status.setAttribute("role", "status");
  var first = document.querySelector("main h2, main .scroll");
  first.parentNode.insertBefore(label, first);
  first.parentNode.insertBefore(status, first);
  input.addEventListener("input", function () {
    var q = input.value.trim().toLowerCase();
    var shown = 0;
    tables.forEach(function (table) {
      var any = false;
      table.querySelectorAll("tbody tr").forEach(function (row) {
        var hit = row.textContent.toLowerCase().indexOf(q) !== -1;
        row.hidden = !hit;
        if (hit) { any = true; shown++; }
      });
      var box = table.closest(".scroll") || table;
      box.hidden = !any;
      var head = box.previousElementSibling;
      if (head && head.tagName === "H2") head.hidden = !any;
    });
    status.textContent = q ? shown + " rows match" : "";
  });
})();
