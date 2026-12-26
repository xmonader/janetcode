// Comments on the diff, by click. A /diff sheet (the diff against HEAD,
// the one /diff comment numbers) gets a "+" on every line a comment can
// name; a comment is kept by the server (agent/diffcomment.go), shows under
// its line, and the tray above the composer sends or discards them all.
// Per-edit diffs elsewhere on the page number lines as of that edit, so
// they are left alone. A sheet draws unified or side by side (diffview.js);
// the comments work the same in both. Everything from the repository goes
// in as text.
(function (global) {
  "use strict";
  global.JanetDiffComments = function ({ log, statusEl, explain }) {
    const tray = document.getElementById("draft-tray");
    const count = document.getElementById("draft-count");
    let drafts = [];
    let shown = "[]";
    const sheets = new WeakMap(); // pre → its parsed patch and layout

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

    async function call(body) {
      let r;
      try {
        r = await fetch("/api/diffcomment", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(body) });
      } catch (_) {
        statusEl.textContent = "Cannot reach janetcode. Is it still running?";
        return false;
      }
      if (!r.ok) statusEl.textContent = (explain(await r.text()) || r.statusText).trim();
      return r.ok;
    }

    // parse numbers a patch's lines as agent.NumberDiff does: the new
    // side's number, a removed line carrying that of the line after it.
    function parse(patch, prefix) {
      const lines = patch.split("\n").map((raw, i) => ({ raw, i, k: "", path: "", n: 0, o: 0, hunk: -1 }));
      let path = "", n = 0, o = 0, hunk = -1, inHunk = false;
      lines.forEach((l, i) => {
        const s = l.raw;
        if (s.startsWith("diff --git ")) { path = ""; inHunk = false; return; }
        if (s.startsWith("@@")) {
          const m = /\+(\d+)(,\d+)? @@/.exec(s);
          inHunk = !!m;
          if (m) { n = Number(m[1]) + (m[2] === ",0" ? 1 : 0); hunk = i; }
          o = Number((/^@@ -(\d+)/.exec(s) || [])[1]) || 0;
          return;
        }
        if (!inHunk) {
          // git ends a name holding a space with a tab, and quotes one
          // holding control characters; neither can be typed as a ref.
          if (s.startsWith("+++ b/")) path = s.slice(6);
          return;
        }
        if (s[0] === "\\") l.k = "\\";
        if (s[0] !== "+" && s[0] !== "-" && s[0] !== " ") return;
        l.k = s[0];
        l.o = o;
        if (s[0] !== "+") o++;
        l.path = path.startsWith(prefix) ? path.slice(prefix.length) : "";
        if (/\s/.test(l.path)) l.path = "";
        l.n = n;
        l.hunk = hunk;
        if (s[0] !== "-") n++;
      });
      // A removed line is named by the line that follows it; with none in
      // the diff there is nothing to name.
      const named = new Set(lines.filter((l) => l.n && l.raw[0] !== "-").map((l) => l.hunk + ":" + l.n));
      for (const l of lines) l.ok = !!(l.path && l.n && named.has(l.hunk + ":" + l.n));
      return lines;
    }

    // files names each file header of the patch: the name to look up the
    // server's reference under, and the first line the patch changes.
    function fileHeads(lines) {
      let head = null;
      for (const l of lines) {
        if (l.raw.startsWith("diff --git ")) { head = l; head.file = { name: "", line: 0 }; }
        else if (!head) continue;
        else if (!l.k && l.raw.startsWith("--- a/")) head.file.name = l.raw.slice(6).replace(/\t$/, "");
        else if (!l.k && l.raw.startsWith("+++ b/")) head.file.name = l.raw.slice(6).replace(/\t$/, "");
        else if ((l.k === "+" || l.k === "-") && !head.file.line) head.file.line = l.n;
      }
    }

    // cell is one line as drawn: the whole row in the unified view (side
    // ""), or one half of a pair. Only one cell of a line takes comments.
    function cell(sheet, l, side) {
      if (!l) return el("span", "dl dl-none");
      const kind = l.n ? { "+": " add", "-": " del" }[l.k] || "" : l.raw.startsWith("@@") ? " hunk" : "";
      const row = el("span", "dl" + kind);
      const gutter = el("span", "dl-gutter");
      // A context line shows on both sides and is commented on the right.
      if (l.ok && !(side === "old" && l.k !== "-")) {
        row.dataset.path = l.path;
        row.dataset.line = l.n;
        row.dataset.i = l.i;
        const what = l.path + " line " + l.n + (l.k === "-" ? ", a removed line" : "");
        const add = button("dl-add", "+", () => openBox(row, l));
        add.setAttribute("aria-label", "Comment on " + what);
        add.title = "Comment on this line";
        add.tabIndex = -1;
        gutter.append(add);
      }
      const n = side === "old" ? l.o || "" : l.n && l.k !== "-" ? l.n : "";
      const num = el("span", "dl-num", n);
      num.setAttribute("aria-hidden", "true");
      const text = el("span", "dl-text", l.runs ? l.raw[0] : l.raw);
      for (const [t, changed] of l.runs || []) text.append(changed ? el("span", "mark", t) : t);
      row.append(gutter, num, text);
      const ref = l.file && sheet.files[l.file.name];
      if (ref) row.insertAdjacentHTML("beforeend", JanetEditor.actions({ ...ref, line: l.file.line }));
      return row;
    }

    // draw fills pre from its sheet, keeping what is being typed.
    function draw(pre) {
      const sheet = sheets.get(pre);
      const split = sheet.wide && JanetDiffView.split();
      const boxes = [...pre.querySelectorAll(".dc-box")].map((b) => {
        const ta = b.querySelector("textarea");
        return { i: b.dataset.i, value: ta.value, focused: document.activeElement === ta };
      });
      pre.classList.toggle("split", split);
      const nodes = split
        ? sheet.rows.map((r) => {
          if (r.full) return cell(sheet, r.full, "");
          const pair = el("div", "dp");
          pair.append(cell(sheet, r.old, "old"), cell(sheet, r.new, "new"));
          return pair;
        })
        : sheet.lines.map((l) => cell(sheet, l, ""));
      pre.replaceChildren(...nodes);
      // One tab stop a sheet; the arrows walk the lines.
      const first = pre.querySelector(".dl-add");
      if (first) first.tabIndex = 0;
      paintSheet(pre);
      for (const b of boxes) {
        const row = pre.querySelector(`.dl[data-i="${b.i}"]`);
        if (row) openBox(row, sheet.lines[b.i], b);
      }
      const k = pre.previousElementSibling;
      k?.querySelectorAll("[data-view-as]").forEach((v) => v.setAttribute("aria-pressed", String((v.dataset.viewAs === "split") === split)));
      const seg = k?.querySelector(".dv-seg");
      if (seg) seg.hidden = !sheet.wide;
    }

    function redraw() { log.querySelectorAll("pre.dc").forEach(draw); }

    // A sheet's width says whether two columns fit; it changes with the
    // window and the drawers. A hidden sheet has none and keeps its last.
    const sizes = new ResizeObserver((seen) => {
      for (const { target: pre } of seen) {
        const sheet = sheets.get(pre);
        if (!pre.clientWidth) continue;
        const wide = pre.clientWidth >= JanetDiffView.MIN_SPLIT;
        if (wide === sheet.wide) continue;
        sheet.wide = wide;
        draw(pre);
      }
    });

    // build draws a /diff sheet's body into pre.
    function build(pre, text, prefix, files) {
      pre.classList.add("dc");
      const lines = parse(text, prefix || "");
      fileHeads(lines);
      sheets.set(pre, { lines, rows: JanetDiffView.layout(lines), files: files || {}, wide: false });
      const seg = el("span", "seg dv-seg");
      seg.setAttribute("role", "group");
      seg.setAttribute("aria-label", "Diff layout");
      seg.hidden = true;
      for (const [as, label] of [["unified", "Unified"], ["split", "Split"]]) {
        const b = button("", label, () => { JanetDiffView.setSplit(as === "split"); redraw(); });
        b.dataset.viewAs = as;
        seg.append(b);
      }
      pre.previousElementSibling?.insertBefore(seg, pre.previousElementSibling.querySelector(".sheet-copy"));
      draw(pre);
      sizes.observe(pre);
    }

    // under is where the next thing belonging to row goes: after the
    // drafts and the box already below it.
    function under(row) {
      let at = row.closest(".dp") || row;
      while (at.nextElementSibling && at.nextElementSibling.matches(".dc-draft, .dc-box")) at = at.nextElementSibling;
      return at;
    }

    // openBox opens the comment box of a line, or with again puts back one
    // that a change of layout took off the page.
    function openBox(row, line, again) {
      const pre = row.closest("pre");
      let at = (row.closest(".dp") || row).nextElementSibling;
      for (; at && at.matches(".dc-draft, .dc-box"); at = at.nextElementSibling) {
        if (at.matches(".dc-box") && at.dataset.i === String(line.i)) { at.querySelector("textarea").focus(); return; }
      }
      const box = el("div", "dc-box");
      box.dataset.i = line.i;
      const ta = el("textarea");
      ta.rows = 2;
      ta.value = again ? again.value : "";
      ta.setAttribute("aria-label", "Comment on " + line.path + " line " + line.n);
      ta.placeholder = "What should change here?";
      // The row is looked up again: the sheet may have been redrawn.
      const close = () => { box.remove(); pre.querySelector(`.dl[data-i="${line.i}"] .dl-add`)?.focus(); };
      let saving = false;
      const save = async () => {
        if (saving || !ta.value.trim()) return;
        saving = true;
        if (await call({ action: "add", path: line.path, line: line.n, seen: line.raw, text: ta.value })) {
          // A redraw while saving puts a copy of the box up.
          pre.querySelector(`.dc-box[data-i="${line.i}"]`)?.remove();
          close();
        }
        saving = false;
      };
      ta.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); save(); }
        if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); close(); }
      });
      box.append(ta, button("act primary dc-save", "Save", save), button("act", "Cancel", close));
      under(row).after(box);
      if (!again || again.focused) ta.focus();
    }

    function paintSheet(pre) {
      pre.querySelectorAll(".dc-draft").forEach((n) => n.remove());
      for (const d of drafts) {
        const row = [...pre.querySelectorAll(".dl[data-line]:not(.del)")]
          .find((r) => r.dataset.path === d.path && Number(r.dataset.line) === d.to);
        if (!row) continue;
        const note = el("div", "dc-draft");
        const remove = button("act", "Remove", () => call({ action: "drop", n: d.n, ref: d.ref, text: d.text }));
        remove.setAttribute("aria-label", "Remove the comment on " + d.ref);
        note.append(el("span", "dc-ref", d.ref), el("span", "dc-text", d.text), remove);
        under(row).after(note);
      }
    }

    function paint(next) {
      const now = JSON.stringify(next || []);
      if (now === shown) return;
      shown = now;
      drafts = next || [];
      tray.hidden = !drafts.length;
      count.textContent = drafts.length ? drafts.length + (drafts.length === 1 ? " comment" : " comments") : "";
      log.querySelectorAll("pre.dc").forEach(paintSheet);
    }

    log.addEventListener("keydown", (ev) => {
      const b = ev.target.closest(".dl-add");
      if (!b || (ev.key !== "ArrowDown" && ev.key !== "ArrowUp")) return;
      ev.preventDefault();
      const all = [...b.closest("pre").querySelectorAll(".dl-add")];
      const to = all[all.indexOf(b) + (ev.key === "ArrowDown" ? 1 : -1)];
      if (to) to.focus();
    });
    log.addEventListener("focusin", (ev) => {
      const b = ev.target.closest(".dl-add");
      if (!b) return;
      b.closest("pre").querySelectorAll(".dl-add").forEach((o) => { o.tabIndex = o === b ? 0 : -1; });
    });
    document.getElementById("draft-send").addEventListener("click", () => call({ action: "send" }));
    document.getElementById("draft-discard").addEventListener("click", () => call({ action: "discard" }));
    return { build, paint };
  };
})(window);
