// Makes a diff of many files reviewable: a header on each file that folds
// it, a list of the files (beside the diff when there is room, folded above
// it when not), and a "reviewed" tick. A folded file's lines are not in the
// page. Ticks are kept in this browser per session, as hashes: a tick
// belongs to the file's diff as it was, and a changed diff loses it.
// diffcomments.js draws the lines; everything from the repository goes in
// as text.
(function (global) {
  "use strict";
  const KEY = "janetcode-reviewed";
  const MAX_SESSIONS = 20, MAX_FILES = 500;
  // A file longer than LARGE lines starts folded; so does what follows the
  // first BUDGET lines of a diff, to keep the page quick.
  const LARGE = 500, BUDGET = 2000;
  // Wider than this, the list sits beside the diff and still leaves two
  // columns of code room (diffview.js MIN_SPLIT).
  const WIDE = 760;

  const load = () => {
    try {
      const v = JSON.parse(localStorage.getItem(KEY));
      return Array.isArray(v) ? v : [];
    } catch (_) { return []; }
  };
  // A tick is [hash of the diff, time of the sheet it was ticked on].
  const ticks = (session) => (load().find((s) => s[0] === session) || [])[1] || {};
  function setTick(session, path, tick) {
    const all = load().filter((s) => s[0] !== session);
    const mine = ticks(session);
    delete mine[path];
    if (tick) mine[path] = tick;
    for (const old of Object.keys(mine).slice(0, -MAX_FILES)) delete mine[old];
    all.push([session, mine]);
    try { localStorage.setItem(KEY, JSON.stringify(all.slice(-MAX_SESSIONS))); } catch (_) {}
  }

  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    return n;
  };
  const button = (cls, text, onClick) => {
    const b = el("button", cls, text);
    b.type = "button";
    if (onClick) b.addEventListener("click", onClick);
    return b;
  };
  const counts = (f) => {
    const n = el("span", "dr-counts");
    if (f.binary) n.append(el("span", "", "binary"));
    else n.append(el("span", "add", "+" + f.add), " ", el("span", "del", "−" + f.del));
    return n;
  };
  const LETTER = { new: "A", deleted: "D", renamed: "R", copied: "C" };
  const title = (f) => f.old && f.old !== f.name ? f.old + " → " + f.name : f.name;
  const what = (f) => f.status || (f.mode && !f.add && !f.del ? "mode changed" : "");

  // create lays the files of one sheet out. fill draws a file's lines into
  // its body and drop takes them out; comments says how many drafts a file
  // has. open is the reader's own folding, kept by the caller across
  // redraws of the sheet.
  global.JanetDiffReview = function ({ files, lines, fold, at, session, open, fill, drop, comments, actions }) {
    const sheetSession = () => session() || "";
    let shown = 0;
    const found = new Set(); // opened by the find bar, to close again
    const views = files.map((f, i) => {
      const size = f.to - f.from;
      const v = {
        f, path: JanetDiffPatch.hash(f.name),
        hash: JanetDiffPatch.hash(lines.slice(f.from, f.to).map((l) => l.raw).join("\n")),
        reason: (fold && fold[i]) || (size > LARGE ? "large, " + size + " lines" : ""),
      };
      const reviewed = ticks(sheetSession())[v.path]?.[0] === v.hash;
      if (!v.reason && !reviewed && i && shown + size > BUDGET) v.reason = "large diff";
      v.open = open.has(i) ? open.get(i) : !v.reason && !reviewed;
      if (v.open) shown += size;
      return v;
    });
    const many = files.length > 1;
    let progress = null, root = null;

    for (const v of views) {
      const { f } = v;
      v.node = el("div", "dr-file");
      v.node.dataset.name = f.name;
      v.head = el("div", "dr-head");
      v.toggle = button("dr-toggle", null, () => set(v, !v.open));
      const chev = el("span", "dr-chev");
      chev.setAttribute("aria-hidden", "true");
      v.toggle.append(chev, el("span", "dr-path", title(f)));
      v.toggle.title = title(f);
      v.note = el("span", "dr-note");
      v.badge = button("dr-comments", null, () => toComment(v));
      v.changed = el("span", "dr-changed", "changed since you reviewed it");
      const label = el("label", "dr-reviewed");
      v.check = el("input");
      v.check.type = "checkbox";
      v.check.setAttribute("aria-label", "Reviewed " + f.name);
      v.check.addEventListener("change", () => tick(v, v.check.checked));
      label.append(v.check, "Reviewed");
      v.head.append(v.toggle);
      if (what(f)) v.head.append(el("span", "dr-status", what(f)));
      v.head.append(counts(f), v.note, v.badge, v.changed, label);
      const act = actions(f);
      if (act) v.head.insertAdjacentHTML("beforeend", act);
      v.body = el("div", "dr-body");
      v.node.append(v.head, v.body);
    }

    function set(v, on, byFind) {
      if (!byFind) { found.delete(v); open.set(v.f.index, on); }
      if (on !== v.open) {
        v.open = on;
        if (on) fill(v.body, v.f);
        else drop(v.body, v.f);
      }
      paint(v);
    }

    // reveal brings a file's header to the top of the sheet.
    function reveal(v) {
      v.head.scrollIntoView({ block: "start" });
      v.toggle.focus({ preventScroll: true });
    }

    function toComment(v) {
      set(v, true);
      v.body.querySelector(".dc-draft")?.scrollIntoView({ block: "center" });
      v.toggle.focus({ preventScroll: true });
    }

    function tick(v, on) {
      setTick(sheetSession(), v.path, on ? [v.hash, at] : null);
      if (on) {
        set(v, false);
        // The lines above what follows are gone: keep the header in sight.
        v.head.scrollIntoView({ block: "nearest" });
      }
      document.dispatchEvent(new CustomEvent("janet:reviewed"));
    }

    function paint(v) {
      const mine = ticks(sheetSession())[v.path];
      const reviewed = mine?.[0] === v.hash;
      // An older sheet differing from a newer tick has not "changed".
      const changed = !!mine && !reviewed && at > mine[1];
      v.reviewed = reviewed;
      const n = comments(v.f);
      v.node.classList.toggle("folded", !v.open);
      v.toggle.setAttribute("aria-expanded", String(v.open));
      v.check.checked = reviewed;
      v.changed.hidden = !changed;
      v.note.textContent = !v.open && v.reason && !reviewed ? "folded: " + v.reason : "";
      v.badge.hidden = !n;
      v.badge.textContent = n === 1 ? "1 comment" : n + " comments";
      v.badge.setAttribute("aria-label", v.badge.textContent + " on " + v.f.name + ", show");
      if (!v.row) return;
      v.row.classList.toggle("reviewed", reviewed);
      v.rowMarks.textContent = [n ? v.badge.textContent : "", changed ? "changed since you reviewed it" : "", reviewed ? "reviewed" : ""]
        .filter(Boolean).join(" · ");
    }

    function refresh() {
      views.forEach(paint);
      if (progress) progress.textContent = views.filter((v) => v.reviewed).length + " of " + views.length + " reviewed";
    }

    // side is the file list with its progress and fold buttons.
    function side() {
      const box = el("div", "dr-side");
      const bar = el("div", "dr-bar");
      progress = el("span", "dr-progress");
      progress.setAttribute("role", "status");
      bar.append(progress,
        button("act", "Fold all", () => views.forEach((v) => set(v, false))),
        button("act", "Unfold all", () => views.forEach((v) => set(v, true))));
      const nav = el("details", "dr-nav");
      const list = el("ul");
      for (const v of views) {
        const li = el("li");
        v.row = button("", null, () => { set(v, true); reveal(v); });
        const slash = v.f.name.lastIndexOf("/");
        const name = el("span", "dr-name");
        name.append(el("b", "", v.f.name.slice(slash + 1)), el("span", "dr-dir", v.f.name.slice(0, slash + 1)));
        const letter = el("span", "dr-letter", LETTER[v.f.status] || "M");
        letter.title = what(v.f) || "modified";
        v.rowMarks = el("span", "dr-marks");
        v.row.title = title(v.f);
        v.row.append(letter, el("span", "sr-only", letter.title), name, counts(v.f), v.rowMarks);
        li.append(v.row);
        list.append(li);
      }
      nav.append(el("summary", "", views.length + " files"), list);
      const landmark = el("nav");
      landmark.setAttribute("aria-label", "Files in this diff");
      landmark.append(nav);
      box.append(bar, landmark);
      return box;
    }

    // mount puts the list beside pre, for a diff of several files.
    function mount(pre) {
      if (!many) return;
      root = el("div", "dr");
      pre.before(root);
      root.append(side(), pre);
      root.closest(".sheet")?.classList.add("dr-multi");
      const nav = root.querySelector(".dr-nav");
      let wide = null;
      new ResizeObserver(() => {
        if (!root.clientWidth || (root.clientWidth >= WIDE) === wide) return;
        wide = root.clientWidth >= WIDE;
        root.classList.toggle("dr-wide", wide);
        nav.open = wide;
      }).observe(root);
    }

    // find opens the folded files that hold q, so the find bar can reach
    // their lines, and closes those it opened for an earlier search.
    function find(q) {
      q = q.toLowerCase();
      let room = 500; // the find bar's own limit on hits
      const want = new Set();
      for (const v of views) {
        if (q.length < 2 || room <= 0 || (v.open && !found.has(v))) continue;
        const hits = lines.slice(v.f.from, v.f.to).filter((l) => l.raw.toLowerCase().includes(q)).length;
        if (hits) { want.add(v); room -= hits; }
      }
      for (const v of [...found]) {
        if (want.has(v) || v.body.querySelector(".dc-box")) continue;
        found.delete(v);
        set(v, false, true);
      }
      for (const v of want) {
        if (!v.open) { found.add(v); set(v, true, true); }
      }
    }

    return { views, mount, refresh, find };
  };
})(window);
