// Comments on the diff, by click. A /diff sheet (the diff against HEAD,
// the one /diff comment numbers) gets a "+" on every line a comment can
// name; a comment is kept by the server (agent/diffcomment.go), shows under
// its line, and the tray above the composer sends or discards them all.
// Per-edit diffs elsewhere on the page number lines as of that edit, so
// they are left alone. Everything from the repository goes in as text.
(function (global) {
  "use strict";
  global.JanetDiffComments = function ({ log, statusEl, explain }) {
    const tray = document.getElementById("draft-tray");
    const count = document.getElementById("draft-count");
    let drafts = [];
    let shown = "[]";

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
      const lines = patch.split("\n").map((raw) => ({ raw, path: "", n: 0, hunk: -1 }));
      let path = "", n = 0, hunk = -1, inHunk = false;
      lines.forEach((l, i) => {
        const s = l.raw;
        if (s.startsWith("diff --git ")) { path = ""; inHunk = false; return; }
        if (s.startsWith("@@")) {
          const m = /\+(\d+)(,\d+)? @@/.exec(s);
          inHunk = !!m;
          if (m) { n = Number(m[1]) + (m[2] === ",0" ? 1 : 0); hunk = i; }
          return;
        }
        if (!inHunk) {
          // git ends a name holding a space with a tab, and quotes one
          // holding control characters; neither can be typed as a ref.
          if (s.startsWith("+++ b/")) path = s.slice(6);
          return;
        }
        if (s[0] !== "+" && s[0] !== "-" && s[0] !== " ") return;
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

    // build draws a /diff sheet's body into pre.
    function build(pre, text, prefix) {
      pre.classList.add("dc");
      let first = true;
      pre.replaceChildren(...parse(text, prefix || "").map((l) => {
        const kind = l.n ? { "+": " add", "-": " del" }[l.raw[0]] || "" : l.raw.startsWith("@@") ? " hunk" : "";
        const row = el("span", "dl" + kind);
        const gutter = el("span", "dl-gutter");
        if (l.ok) {
          row.dataset.path = l.path;
          row.dataset.line = l.n;
          const what = l.path + " line " + l.n + (l.raw[0] === "-" ? ", a removed line" : "");
          const add = button("dl-add", "+", () => openBox(row, l));
          add.setAttribute("aria-label", "Comment on " + what);
          add.title = "Comment on this line";
          // One tab stop a sheet; the arrows walk the lines.
          add.tabIndex = first ? 0 : -1;
          first = false;
          gutter.append(add);
        }
        const num = el("span", "dl-num", l.n && l.raw[0] !== "-" ? l.n : "");
        num.setAttribute("aria-hidden", "true");
        row.append(gutter, num, el("span", "dl-text", l.raw));
        return row;
      }));
      paintSheet(pre);
    }

    // under is where the next thing belonging to row goes: after the
    // drafts and the box already below it.
    function under(row) {
      let at = row;
      while (at.nextElementSibling && at.nextElementSibling.matches(".dc-draft, .dc-box")) at = at.nextElementSibling;
      return at;
    }

    function openBox(row, line) {
      let at = row.nextElementSibling;
      while (at && at.matches(".dc-draft")) at = at.nextElementSibling;
      if (at && at.matches(".dc-box")) { at.querySelector("textarea").focus(); return; }
      const box = el("div", "dc-box");
      const ta = el("textarea");
      ta.rows = 2;
      ta.setAttribute("aria-label", "Comment on " + line.path + " line " + line.n);
      ta.placeholder = "What should change here?";
      const close = () => { box.remove(); row.querySelector(".dl-add").focus(); };
      let saving = false;
      const save = async () => {
        if (saving || !ta.value.trim()) return;
        saving = true;
        if (await call({ action: "add", path: line.path, line: line.n, seen: line.raw, text: ta.value })) close();
        saving = false;
      };
      ta.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); save(); }
        if (ev.key === "Escape") { ev.preventDefault(); ev.stopPropagation(); close(); }
      });
      box.append(ta, button("act primary dc-save", "Save", save), button("act", "Cancel", close));
      under(row).after(box);
      ta.focus();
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
