// Copy path and Open in editor, on whatever names a file: changed-file
// rows, tool cards and /diff file headers. The path is the server's
// (paths.go), never read from the page's text. Open goes through the
// editor's own URL scheme, so it shows only when the server says this
// browser is on the workspace's machine (html[data-editor="1"], see
// app.css) and the reader has not turned it off.
(function (global) {
  "use strict";
  const KEY = "janetcode-editor";
  const SCHEMES = { vscode: "vscode://file", cursor: "cursor://file", zed: "zed://file" };
  const HINT = "Pick your editor and the file opens.";

  // url is the editor's link to a line of an absolute path, "" for anything
  // else. Each segment is encoded, so a name cannot end the path early.
  function url(editor, path, line) {
    const scheme = SCHEMES[editor];
    let p = String(path || "");
    if (/^[A-Za-z]:[\\/]/.test(p)) p = "/" + p.replace(/\\/g, "/");
    if (!scheme || p[0] !== "/" || p[1] === "/") return "";
    const enc = p.split("/").map((s, i) => (i === 1 && /^[A-Za-z]:$/.test(s) ? s : encodeURIComponent(s))).join("/");
    // Always a line: without one, a name ending ":12" would be read as one.
    return scheme + enc + ":" + Math.max(1, Math.floor(Number(line)) || 1);
  }

  const esc = (s) => global.JanetRender.esc(s);
  // downloadURL is the server's copy of a file (download.go).
  const downloadURL = (path) => global.JanetPath("/api/download?path=" + encodeURIComponent(path));
  // actions is the buttons for one file reference, as markup.
  function actions(ref) {
    if (!ref || !ref.path) return "";
    const name = ref.path.split(/[\\/]/).pop();
    const data = `data-path="${esc(ref.path)}" data-line="${Number(ref.line) || 0}"`;
    const button = (cls, icon, label) =>
      `<button type="button" class="fa-btn ${cls}" ${data} title="${esc(label)}" aria-label="${esc(label + ": " + name)}">${global.JanetRender.icon(icon)}</button>`;
    const get = ref.download
      ? `<a class="fa-btn fa-get" href="${esc(downloadURL(ref.path))}" download title="Download" aria-label="${esc("Download: " + name)}">${global.JanetRender.icon("download")}</a>` : "";
    return `<span class="fa">${get}${ref.open ? button("fa-open", "external", "Open in editor") : ""}${button("fa-copy", "copy", "Copy path")}</span>`;
  }

  const choice = () => { try { return localStorage.getItem(KEY) || ""; } catch (_) { return ""; } };
  let can = false;
  let pending = null; // the file waiting for an editor to be picked
  function paint() {
    const root = document.documentElement;
    if (can && choice() !== "none") root.dataset.editor = "1";
    else delete root.dataset.editor;
    const set = document.getElementById("editor-set");
    set.hidden = !can;
    set.querySelectorAll("[data-editor-id]").forEach((b) => {
      const on = b.dataset.editorId === choice();
      b.classList.toggle("on", on);
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
  }

  const status = () => document.getElementById("status");
  function dropPending() {
    pending = null;
    if (status().textContent === HINT) status().textContent = "";
  }

  const api = {
    url,
    actions,
    downloadURL,
    setCan: (v) => { if (can !== !!v) { can = !!v; paint(); } },
    // go follows a link; the page tests replace it.
    go: (link) => { window.location.href = link; },
  };

  function open(path, line) {
    const link = url(choice(), path, line);
    if (link) api.go(link);
  }

  async function copy(btn, path) {
    try {
      await navigator.clipboard.writeText(path);
    } catch (_) {
      // No clipboard off loopback over plain http: show it to select.
      status().textContent = path;
      return;
    }
    status().textContent = "Path copied";
    btn.innerHTML = global.JanetRender.icon("check");
    setTimeout(() => { btn.innerHTML = global.JanetRender.icon("copy"); }, 1500);
  }

  // Capture: the rows these buttons sit in open and close on a click.
  document.addEventListener("click", (ev) => {
    const btn = ev.target.closest(".fa-btn");
    if (!btn) return;
    ev.stopPropagation();
    // A download link does its own work; only the row under it must not open.
    if (btn.classList.contains("fa-get")) return;
    ev.preventDefault();
    const { path, line } = btn.dataset;
    if (btn.classList.contains("fa-copy")) { copy(btn, path); return; }
    if (choice()) { open(path, line); return; }
    pending = { path, line };
    document.getElementById("settings-btn").click();
    status().textContent = HINT;
    document.querySelector("#editor-seg button").focus();
  }, true);

  document.addEventListener("DOMContentLoaded", () => {
    document.getElementById("editor-seg").addEventListener("click", (ev) => {
      const b = ev.target.closest("[data-editor-id]");
      if (!b) return;
      try { localStorage.setItem(KEY, b.dataset.editorId); } catch (_) {}
      paint();
      const next = pending;
      if (!next) return;
      dropPending();
      document.getElementById("settings").hidden = true;
      open(next.path, next.line);
    });
    // Closing settings without a pick answers the question too.
    const settings = document.getElementById("settings");
    new MutationObserver(() => { if (settings.hidden && pending) dropPending(); }).observe(settings, { attributes: true, attributeFilter: ["hidden"] });
    paint();
  });

  global.JanetEditor = api;
})(window);
