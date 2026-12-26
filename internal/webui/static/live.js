// Live sessions: the conversations running at the same time, listed in the
// sidebar with what each is doing. The main one is at /, the others at
// /s/<n>/ (base.js, live.go), and going between them is a full page load.
(function (global) {
  "use strict";
  const box = document.getElementById("live-box");
  if (!box) return;
  const list = document.getElementById("live-list");
  const note = document.getElementById("live-note");
  const newBtn = document.getElementById("live-new");
  const here = global.JanetBase + "/";
  const observing = new URLSearchParams(location.search).has("observe");
  let data = null;
  let timer = 0;
  const waiting = new Set();

  const titleOf = (s) => s.title || (s.n === 0 ? "Main session" : "New session");

  function say(text) {
    note.textContent = text || "";
    note.hidden = !text;
  }

  // A browser keeps a page it left, for Back, with its event stream still
  // open. Going between sessions a few times used up the six connections it
  // gives one server, and the next page never loaded its data. So a page
  // that is left closes its stream, and one that is shown again from that
  // store is loaded afresh.
  global.addEventListener("pagehide", () => { if (global.__es) global.__es.close(); });
  global.addEventListener("pageshow", (ev) => { if (ev.persisted) location.reload(); });

  function go(path) {
    if (path === here) return;
    // The turn goes on in its own process and the draft is saved: leaving
    // is not something to ask about (extras.js).
    global.JanetLeaving = true;
    location.assign(path);
  }

  async function read() {
    try {
      const r = await fetch("/api/live", { cache: "no-store" });
      if (!r.ok) return null;
      return await r.json();
    } catch (_) {
      return null;
    }
  }

  async function post(body) {
    try {
      const r = await fetch("/api/live", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) });
      if (r.ok) return { ok: true, data: await r.json() };
      const text = await r.text();
      let message = text;
      try { message = JSON.parse(text).error || text; } catch (_) { /* plain text */ }
      return { ok: false, error: message.trim() || r.statusText };
    } catch (_) {
      return { ok: false, error: "Cannot reach janetcode. Is it still running?" };
    }
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }

  function row(s) {
    const li = el("li", "live-row" + (s.path === here ? " on" : ""));
    li.dataset.n = s.n;
    const open = el("button", "live-go");
    open.type = "button";
    open.dataset.path = s.path;
    if (s.path === here) open.setAttribute("aria-current", "page");
    open.title = s.error || titleOf(s);
    const state = s.state === "needs you" ? "needs" : s.state;
    open.append(el("span", "live-dot st-" + state), el("span", "live-title", titleOf(s)), el("span", "live-state st-" + state, s.state));
    li.append(open);
    if (s.n > 0 && !observing) {
      const stop = el("button", "live-stop", "✕");
      stop.type = "button";
      stop.dataset.stop = s.n;
      const label = s.state === "stopped" ? "Remove from the list" : "Stop this session";
      stop.title = label;
      stop.setAttribute("aria-label", label + ": " + titleOf(s));
      li.append(stop);
    }
    if (s.error) li.append(el("span", "live-error", s.error));
    return li;
  }

  // draw rebuilds the list only when it changed, so a poll never takes the
  // focus or a click away.
  let drawn = "";
  let refused = "";
  function draw() {
    const rows = data.sessions.length > 1 ? data.sessions : [];
    const sig = JSON.stringify([rows, data.offered, data.reason]);
    if (sig === drawn) return;
    drawn = sig;
    box.hidden = false;
    list.replaceChildren(...rows.map(row));
    list.hidden = !rows.length;
    newBtn.hidden = !data.offered || observing;
    // The reason goes away once the feature is back.
    if (!data.offered) say(data.reason);
    else if (note.textContent === refused) say("");
    refused = data.reason;
  }

  // The header counts the other sessions waiting for an answer, on screens
  // too narrow to show the list as well, and so does the tab's title.
  const chip = document.getElementById("needs-chip");
  const needing = () => (data && !observing ? data.sessions.filter((s) => s.state === "needs you" && s.path !== here) : []);
  function paintNeeds() {
    const n = needing().length;
    chip.hidden = !n;
    chip.textContent = n + (n === 1 ? " needs you" : " need you");
    // The title is repainted only for a new count: the rest of it is app.js's.
    if (n === (global.JanetNeeds || 0) || !global.JanetApp) return;
    global.JanetNeeds = n;
    global.JanetApp.repaintTitle();
  }
  // The next one down the list from this session, going round.
  function goNeeding() {
    const at = data ? data.sessions.findIndex((s) => s.path === here) : -1;
    const want = needing();
    const next = want.find((s) => data.sessions.indexOf(s) > at) || want[0];
    if (next) go(next.path);
  }
  chip.addEventListener("click", goNeeding);
  // Alt+N, left alone while there is nowhere to go: some layouts type
  // with it.
  document.addEventListener("keydown", (ev) => {
    if (!ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.code !== "KeyN" || !needing().length) return;
    ev.preventDefault();
    goNeeding();
  });

  // A session other than the one on screen that starts waiting for an
  // answer is said, since its own page is not there to say it.
  function announce() {
    for (const s of data.sessions) {
      const asks = s.state === "needs you";
      if (asks && s.path !== here && !waiting.has(s.path) && global.JanetLiveNotify) {
        global.JanetLiveNotify(titleOf(s) + " is waiting for your answer");
      }
      if (asks) waiting.add(s.path);
      else waiting.delete(s.path);
    }
  }

  async function refresh() {
    clearTimeout(timer);
    const next = await read();
    if (next) {
      data = next;
      announce();
      paintNeeds();
      draw();
    }
    timer = setTimeout(refresh, document.hidden ? 5000 : 2500);
  }

  async function start(resume) {
    if (observing) return say("This page is watching read-only.");
    if (!data || !data.offered) {
      const why = (data && data.reason) || "Live sessions are not available here.";
      say(why);
      document.getElementById("status").textContent = why;
      return;
    }
    const what = resume ? "Open this conversation live, beside the one on screen?" : "Start another live session beside this one?";
    if (!global.confirm(what + "\n\nBoth work in the same files (" + data.dir + "), so they can overwrite each other's changes. Spending and run limits apply to each session on its own.")) return;
    newBtn.disabled = true;
    say("Starting…");
    const r = await post({ action: "start", resume: resume || "" });
    newBtn.disabled = false;
    if (!r.ok) {
      say(r.error);
      refresh();
      return;
    }
    say("");
    go(r.data.path);
  }

  // openHolder goes to the live session that has the conversation id open,
  // and is false when none has.
  async function openHolder(id) {
    const now = await read();
    const s = now && now.sessions.find((x) => x.session === id && x.state !== "stopped" && x.path !== here);
    if (!s) return false;
    go(s.path);
    return true;
  }

  list.addEventListener("click", async (ev) => {
    const open = ev.target.closest(".live-go");
    if (open) return go(open.dataset.path);
    const stop = ev.target.closest("[data-stop]");
    if (!stop) return;
    const s = data.sessions.find((x) => x.n === Number(stop.dataset.stop));
    if (!s) return;
    if ((s.state === "working" || s.state === "needs you") && !global.confirm("Stop \"" + titleOf(s) + "\"? Its turn is cut off.")) return;
    const r = await post({ action: "stop", n: s.n });
    if (!r.ok) say(r.error);
    else if (s.path === here) return go("/");
    refresh();
  });
  newBtn.addEventListener("click", () => start());
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });

  // A guest link is made from the main session only.
  if (global.JanetBase) {
    const share = document.getElementById("share-btn");
    if (share) share.hidden = true;
  }

  global.JanetLive = { start, openHolder, offered: () => !!(data && data.offered) && !observing };
  refresh();
})(window);
