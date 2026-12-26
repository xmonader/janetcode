// Draws the diff sheets, and takes comments by click. A /diff sheet (the diff against HEAD,
// the one /diff comment numbers) gets a "+" on every line a comment can
// name; a comment is kept by the server (agent/diffcomment.go), shows under
// its line, and the tray above the composer sends or discards them all.
// Per-edit diffs elsewhere on the page number lines as of that edit, so
// they are left alone, as is a comparison of checkpoints. A sheet draws
// unified or side by side (diffview.js); the comments work the same in
// both. Its files fold and are ticked off (diffreview.js). Everything from
// the repository goes in as text.
(function (global) {
  "use strict";
  global.JanetDiffComments = function ({ log, statusEl, explain, session }) {
    const tray = document.getElementById("draft-tray");
    const count = document.getElementById("draft-count");
    let drafts = [];
    let shown = "[]";
    const sheets = new WeakMap(); // pre → its parsed patch and files
    // What the reader folded or unfolded, by sheet, for when it is redrawn.
    const folding = new Map();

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
      return row;
    }

    // The header lines a file's own header says already.
    const SAID = /^(diff --git |index |--- |\+\+\+ )/;

    // rows draws the lines from..to. Words are compared here, so a folded
    // file costs nothing.
    function rows(sheet, from, to, split) {
      const part = sheet.lines.slice(from, to).filter((l) => l.k || !SAID.test(l.raw));
      const paired = JanetDiffView.layout(part);
      if (!split) return part.map((l) => cell(sheet, l, ""));
      return paired.map((r) => {
        if (r.full) return cell(sheet, r.full, "");
        const pair = el("div", "dp");
        pair.append(cell(sheet, r.old, "old"), cell(sheet, r.new, "new"));
        return pair;
      });
    }

    // stash keeps what is being typed in the boxes of a file about to leave
    // the page, and unstash puts it back.
    function stash(body, f) {
      const boxes = [...body.querySelectorAll(".dc-box")].map((b) => {
        const ta = b.querySelector("textarea");
        return { i: b.dataset.i, value: ta.value, focused: document.activeElement === ta };
      });
      if (boxes.length) f.typed = boxes;
    }
    function unstash(pre, f) {
      const sheet = sheets.get(pre);
      for (const b of f.typed || []) {
        const row = pre.querySelector(`.dl[data-i="${b.i}"]`);
        if (row) openBox(row, sheet.lines[b.i], b);
      }
      f.typed = null;
    }

    // One tab stop a sheet; the arrows walk the lines.
    function tabStop(pre) {
      const all = [...pre.querySelectorAll(".dl-add")];
      if (all.length && !all.some((b) => b.tabIndex === 0)) all[0].tabIndex = 0;
    }

    // draw fills pre from its sheet, keeping what is being typed.
    function draw(pre) {
      const sheet = sheets.get(pre);
      const split = sheet.wide && JanetDiffView.split();
      const views = sheet.review.views;
      for (const v of views) stash(v.body, v.f);
      pre.classList.toggle("split", split);
      const nodes = [];
      let at = 0;
      for (const v of views) {
        nodes.push(...rows(sheet, at, v.f.from, split), v.node);
        v.body.replaceChildren(...(v.open ? rows(sheet, v.f.from, v.f.to, split) : []));
        at = v.f.to;
      }
      nodes.push(...rows(sheet, at, sheet.lines.length, split));
      pre.replaceChildren(...nodes);
      tabStop(pre);
      paintSheet(pre);
      for (const v of views) if (v.open) unstash(pre, v.f);
      paintLayout(pre);
    }

    // paintLayout shows the layout buttons where two columns fit.
    function paintLayout(pre) {
      const sheet = sheets.get(pre);
      const split = sheet.wide && JanetDiffView.split();
      const k = pre.closest(".sheet")?.querySelector(":scope > .k");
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
        // Drawn again only if the lines move: a large diff is not cheap.
        if (JanetDiffView.split()) draw(pre);
        else paintLayout(pre);
      }
    });

    // build draws a diff sheet's body into pre. data is what the server
    // said of it: a sheet that takes comments has diff set.
    function build(pre, e) {
      const data = e.data;
      pre.classList.add("dc");
      const { lines, files } = JanetDiffPatch.parse(e.text || "", data.prefix || "");
      if (!data.diff) for (const l of lines) l.ok = false;
      const sheet = { lines, wide: false };
      sheets.set(pre, sheet);
      const key = e.id + " " + e.at; // ids start again in another session
      if (!folding.has(key)) folding.set(key, new Map());
      sheet.review = JanetDiffReview({
        files, lines, fold: data.fold, session,
        at: Date.parse(e.at) || 0,
        open: folding.get(key),
        fill: (body, f) => {
          body.replaceChildren(...rows(sheet, f.from, f.to, pre.classList.contains("split")));
          tabStop(pre);
          paintSheet(pre);
          unstash(pre, f);
        },
        drop: (body, f) => {
          stash(body, f);
          body.replaceChildren();
          tabStop(pre);
        },
        comments: (f) => !f.cpath || !data.diff ? 0 : drafts.filter((d) => d.path === f.cpath &&
          lines.slice(f.from, f.to).some((l) => l.ok && l.k !== "-" && l.n === d.to)).length,
        actions: (f) => {
          const ref = data.files && data.files[f.ref];
          return ref ? JanetEditor.actions({ ...ref, line: f.line }) : "";
        },
      });
      const seg = el("span", "seg dv-seg");
      seg.setAttribute("role", "group");
      seg.setAttribute("aria-label", "Diff layout");
      seg.hidden = true;
      for (const [as, label] of [["unified", "Unified"], ["split", "Split"]]) {
        const b = button("", label, () => { JanetDiffView.setSplit(as === "split"); redraw(); });
        b.dataset.viewAs = as;
        seg.append(b);
      }
      const k = pre.previousElementSibling;
      k?.insertBefore(seg, k.querySelector(".sheet-copy"));
      sheet.review.mount(pre);
      draw(pre);
      sheet.review.refresh();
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
          // A file folded meanwhile holds it until it is opened.
          for (const v of sheets.get(pre).review.views) v.f.typed = v.f.typed?.filter((b) => b.i !== String(line.i));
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
      log.querySelectorAll("pre.dc").forEach((pre) => {
        paintSheet(pre);
        sheets.get(pre).review.refresh();
      });
    }

    document.addEventListener("janet:reviewed", () => log.querySelectorAll("pre.dc").forEach((pre) => sheets.get(pre).review.refresh()));
    document.addEventListener("janet:find", (ev) => log.querySelectorAll("pre.dc").forEach((pre) => sheets.get(pre).review.find(ev.detail)));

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
