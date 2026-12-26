// Big pastes in the composer. As in the terminal, over ten lines or a
// thousand characters a paste is kept aside and the box holds a short
// placeholder, [paste #1 +240 lines], where it was pasted. A chip above the
// box names each one, and opens it to read, edit, put back as text or
// remove. On sending, the placeholder is replaced by exactly the text.
// The chips follow what is in the box, so Ctrl+Z, recall and a queue edit
// need no bookkeeping of their own: the texts are only ever added to.
(function (global) {
  "use strict";
  const LINES = 10, CHARS = 1000;
  const TOKEN = /\[paste #(\d+) \+\d+ lines?\]/g;
  // The most kept beside a draft for a reload. A draft is in localStorage
  // already; this only bounds what a paste adds to it.
  const KEEP = 200000;

  const lineCount = (s) => s.split("\n").length;
  const plural = (n) => n + (n === 1 ? " line" : " lines");
  // The same test as the terminal's: ten newlines, or a thousand bytes.
  const big = (s) => lineCount(s) > LINES || new Blob([s]).size > CHARS;

  global.JanetPaste = function ({ input, icon, stick, follow, announce }) {
    const row = document.getElementById("paste-chips");
    const panel = document.getElementById("paste-edit");
    const area = document.getElementById("paste-text");
    const note = document.getElementById("paste-note");
    const store = new Map(); // number → {token, text, label}
    let last = 0;
    let open = 0; // the number the panel shows, or 0
    let shown = "";

    function keep(text, label) {
      const n = ++last;
      const token = `[paste #${n} +${plural(lineCount(text))}]`;
      store.set(n, { token, text, label: label || "Pasted text" });
      return token;
    }
    // The pastes s holds a whole placeholder of.
    function held(s) {
      const out = [];
      for (const m of s.matchAll(TOKEN)) {
        const p = store.get(Number(m[1]));
        if (p && p.token === m[0]) out.push({ n: Number(m[1]), p, at: m.index, end: m.index + m[0].length });
      }
      return out;
    }
    const expand = (s) => s.replace(TOKEN, (m, n) => {
      const p = store.get(Number(n));
      return p && p.token === m ? p.text : m;
    });
    // shrink is what the box should hold for text: a placeholder when it is
    // big, or when force says it must not be read as typed (a paste that
    // starts like a command).
    const shrink = (text, force, label) => (force || big(text) ? keep(text, label) : text);

    // Edits go through the browser's own editing so Ctrl+Z undoes them.
    function replace(from, to, text) {
      input.focus();
      input.setSelectionRange(from, to);
      const ok = text ? document.execCommand("insertText", false, text) : from === to || document.execCommand("delete");
      if (ok) return;
      input.setRangeText(text, from, to, "end");
      input.dispatchEvent(new Event("input"));
    }
    // A selection that cuts into a placeholder takes all of it: half of one
    // would send as brackets and the text would be gone.
    function whole(from, to) {
      for (const t of held(input.value)) {
        if (from > t.at && from < t.end) from = t.at;
        if (to > t.at && to < t.end) to = t.end;
      }
      return [from, to];
    }

    function paint() {
      const list = held(input.value);
      const sig = list.map((t) => t.n).join(",");
      if (sig === shown) return;
      shown = sig;
      const was = stick();
      row.hidden = !list.length;
      row.replaceChildren(...list.map(({ n, p }) => {
        const chip = document.createElement("span");
        chip.className = "file-chip paste-chip";
        const name = `${p.label} #${n} · ${plural(lineCount(p.text))}`;
        const view = document.createElement("button");
        view.type = "button";
        view.className = "paste-open";
        view.dataset.n = n;
        view.textContent = name;
        view.title = "Read or edit";
        view.setAttribute("aria-label", "Open " + name);
        const x = document.createElement("button");
        x.type = "button";
        x.className = "paste-x";
        x.dataset.n = n;
        x.innerHTML = icon("x");
        x.setAttribute("aria-label", "Remove " + name);
        chip.append(view, x);
        return chip;
      }));
      if (open && !list.some((t) => t.n === open)) hide();
      follow(was);
    }

    function show(n) {
      const p = store.get(n);
      if (!p) return;
      if (open) done();
      const was = stick();
      open = n;
      document.getElementById("paste-title").textContent = `${p.label} #${n}`;
      area.value = p.text;
      panel.hidden = false;
      follow(was);
      area.focus();
      area.setSelectionRange(0, 0);
      area.scrollTop = 0;
    }
    function hide() {
      const was = stick();
      open = 0;
      panel.hidden = true;
      follow(was);
    }
    // act closes the panel and does to its paste what was asked: "done"
    // keeps the edit, "text" puts it in the box, "remove" drops it.
    function act(how, n) {
      const t = held(input.value).find((x) => x.n === n);
      const editing = open === n;
      const text = editing ? area.value : store.get(n)?.text;
      if (editing) hide();
      if (!t) return;
      if (how === "remove" || (how === "done" && !text)) replace(t.at, t.end, "");
      else if (how === "text") replace(t.at, t.end, text);
      else if (text !== t.p.text) replace(t.at, t.end, keep(text, t.p.label));
      else input.focus();
    }
    // done keeps what the open panel holds; a send calls it first.
    function done() { if (open) act("done", open); }

    row.addEventListener("click", (ev) => {
      const b = ev.target.closest("button[data-n]");
      if (!b) return;
      if (b.classList.contains("paste-x")) act("remove", Number(b.dataset.n));
      else show(Number(b.dataset.n));
    });
    panel.addEventListener("click", (ev) => {
      const b = ev.target.closest("button[data-paste]");
      if (b && open) act(b.dataset.paste, open);
    });
    panel.addEventListener("keydown", (ev) => {
      if (ev.key !== "Escape" || ev.isComposing) return;
      // Not the turn's Esc.
      ev.preventDefault();
      ev.stopPropagation();
      done();
    });

    input.addEventListener("paste", (ev) => {
      // Files and images are app.js's to upload.
      if (ev.clipboardData?.files.length) return;
      const text = (ev.clipboardData?.getData("text/plain") || "").replace(/\r\n?/g, "\n");
      if (!big(text)) return;
      ev.preventDefault();
      const [from, to] = whole(input.selectionStart, input.selectionEnd);
      replace(from, to, keep(text));
      announce("Pasted text kept as a chip, " + plural(lineCount(text)));
    });
    // A placeholder copied out of the box is its text, not its brackets.
    for (const type of ["copy", "cut"]) {
      input.addEventListener(type, (ev) => {
        const [from, to] = whole(input.selectionStart, input.selectionEnd);
        const part = input.value.slice(from, to);
        if (!held(part).length) return;
        ev.preventDefault();
        ev.clipboardData.setData("text/plain", expand(part));
        if (type === "cut") replace(from, to, "");
      });
    }
    // Backspace, Delete and typing treat a placeholder as one character.
    input.addEventListener("keydown", (ev) => {
      let from = input.selectionStart, to = input.selectionEnd;
      const erase = ev.key === "Backspace" || ev.key === "Delete";
      if (!erase && (ev.key.length !== 1 || ev.ctrlKey || ev.metaKey)) return;
      if (from !== to) {
        input.setSelectionRange(...whole(from, to));
        return;
      }
      for (const t of held(input.value)) {
        const inside = from > t.at && from < t.end;
        if (ev.key === "Backspace" && (inside || from === t.end)) input.setSelectionRange(t.at, t.end);
        else if (ev.key === "Delete" && (inside || from === t.at)) input.setSelectionRange(t.at, t.end);
        else if (!erase && inside) input.setSelectionRange(t.end, t.end);
      }
    });

    function say(text) {
      if (note.textContent === text) return;
      const was = stick();
      note.textContent = text;
      note.hidden = !text;
      follow(was);
    }
    // save keeps the draft's pastes under key, beside the draft itself.
    function save(key) {
      const out = {};
      let size = 0, lost = 0;
      for (const { n, p } of held(input.value)) {
        if (size + p.text.length > KEEP) { lost++; continue; }
        size += p.text.length;
        out[n] = { text: p.text, label: p.label };
      }
      try {
        if (Object.keys(out).length) localStorage.setItem(key, JSON.stringify(out));
        else localStorage.removeItem(key);
      } catch (_) {
        lost += Object.keys(out).length;
      }
      say(lost ? "A paste here is too big to be kept if the page reloads: send it, or keep a copy." : "");
    }
    // restore gives a saved draft its pastes back, under fresh numbers so
    // they cannot meet ones this page already holds. A placeholder whose
    // text was not kept is taken out, and said so.
    function restore(key, draft) {
      let saved = {};
      try { saved = JSON.parse(localStorage.getItem(key) || "{}") || {}; } catch (_) {}
      let lost = 0;
      const out = draft.replace(TOKEN, (m, n) => {
        const p = saved[n];
        if (p && typeof p.text === "string") return keep(p.text, p.label);
        lost++;
        return "";
      });
      if (lost) say("A big paste in this draft was not kept across the reload: paste it again.");
      return out;
    }
    // reset closes the panel when the box is given another conversation.
    function reset() {
      if (open) hide();
      say("");
    }

    return { big, shrink, expand, replace, whole, paint, done, save, restore, reset };
  };
})(window);
