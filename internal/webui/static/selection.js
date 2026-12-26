// What a selection in tool output, a diff or the terminal adds to the
// prompt: a short origin line and the text in a code fence. quote.js offers
// it and puts it in. Only text is read, never HTML, and a diff is read line
// by line so that no gutter or comment button comes along.
(function (global) {
  "use strict";
  const PLACES = ".tool pre.out, .tool pre.diff, .sheet pre.sheetbody";
  const elem = (n) => (n && n.nodeType === 1 ? n : n?.parentElement);
  const oneLine = (s) => String(s || "").replace(/\s+/g, " ").trim();
  const trim = (s) => s.replace(/\u200b/g, "").replace(/^\n+|\s+$/g, "");

  // fenced is the block itself. The fence is longer than any run of
  // backticks in the text, so nothing in it can close it early.
  // An @ in the origin line is escaped, so that a command or path shown there
  // does not attach the file it names; the server attaches none from a fence.
  function fenced(from, lang, text) {
    const origin = from.replace(/(^|[^\w])@/g, "$1\\@");
    const longest = Math.max(2, ...(text.match(/`+/g) || []).map((m) => m.length));
    const fence = "`".repeat(longest + 1);
    return { origin, block: `${origin}\n${fence}${lang}\n${text}\n${fence}` };
  }

  // The part of range inside node, as text.
  function inside(range, node) {
    if (!range.intersectsNode(node)) return "";
    const r = document.createRange();
    r.selectNodeContents(node);
    if (range.compareBoundaryPoints(Range.START_TO_START, r) > 0) r.setStart(range.startContainer, range.startOffset);
    if (range.compareBoundaryPoints(Range.END_TO_END, r) < 0) r.setEnd(range.endContainer, range.endOffset);
    return r.toString();
  }

  function span(numbers) {
    const lo = Math.min(...numbers), hi = Math.max(...numbers);
    return lo === hi ? "line " + lo : `lines ${lo}-${hi}`;
  }
  // kept is the new side's line numbers, gone those a removed line stood at.
  function diffBlock(path, lines, kept, gone) {
    if (!lines.length) return null;
    const where = kept.length ? span(kept) : gone.length ? "removed at " + span(gone) : "";
    return fenced([oneLine(path) || "Diff", where].filter(Boolean).join(", "), "diff", lines.join("\n"));
  }

  // A tool card's own diff (render.js): one line of text per line, the
  // number gutter being "12 │ " in front of the +, - or space.
  function preview(range, pre, e) {
    const before = document.createRange();
    before.selectNodeContents(pre);
    before.setEnd(range.startContainer, range.startOffset);
    const from = before.toString().length, to = from + inside(range, pre).length;
    const numbered = !!pre.querySelector(".ln");
    const lines = [], kept = [], gone = [];
    let at = 0;
    const all = pre.textContent.split("\n");
    // A preview that ends in a newline draws one more, empty, line.
    if (String(e.preview).endsWith("\n")) all.pop();
    for (let line of all) {
      const start = at, end = at + line.length;
      at = end + 1;
      if (end <= from || start >= to) continue;
      const m = numbered && /^ *(\d+) │ /.exec(line);
      if (m) {
        line = line.slice(m[0].length);
        (line.startsWith("-") ? gone : kept).push(Number(m[1]));
      } else if (numbered && /^ *… \d+ unchanged lines$/.test(line)) line = "…";
      lines.push(line);
    }
    // The summary names the file as the project does, the link in full.
    const full = e.file?.path || "", short = oneLine(e.summary);
    return diffBlock(!full || full.endsWith("/" + short) ? short : full, lines, kept, gone);
  }

  // A /diff sheet (diffcomments.js). Each line is a .dl with its text in
  // .dl-text, inside the .dr-file that names its file (diffreview.js); a line
  // that takes comments has the name to type for it in data-path. Side by side,
  // a .dp holds a removed line and the one that replaced it: each run of
  // changes reads removed first, and an unchanged line once.
  function sheet(range, pre) {
    const files = [];
    let file = null, at = null;
    const pairs = new Set();
    const flush = () => {
      if (!file) return;
      for (const row of [...file.dels, ...file.adds]) take(row);
      file.dels = [];
      file.adds = [];
    };
    function take(row) {
      const text = row.querySelector(".dl-text").textContent;
      file.lines.push(text);
      if (row.classList.contains("del")) {
        if (row.dataset.line) file.gone.push(Number(row.dataset.line));
      } else {
        const n = Number(row.querySelector(".dl-num")?.textContent);
        if (n) file.kept.push(n);
      }
    }
    const open = () => {
      flush();
      file = { path: "", named: "", hunk: false, lines: [], kept: [], gone: [], dels: [], adds: [] };
      files.push(file);
    };
    const picked = (row) => {
      const text = row.querySelector(".dl-text");
      return !!text && inside(range, text) !== "";
    };
    for (const row of pre.querySelectorAll(".dl:not(.dl-none)")) {
      const text = row.querySelector(".dl-text")?.textContent || "";
      const box = row.closest(".dr-file");
      if (!box) continue;
      if (box !== at) {
        open();
        at = box;
        file.named = box.dataset.name;
      }
      if (row.dataset.path) file.path = row.dataset.path;
      if (text.startsWith("@@")) file.hunk = true;
      if (!file.hunk) continue;
      const pair = row.closest(".dp");
      if (pair) {
        if (pairs.has(pair)) continue;
        pairs.add(pair);
        const cells = [...pair.querySelectorAll(".dl:not(.dl-none)")];
        if (cells.some((c) => c.classList.contains("add") || c.classList.contains("del"))) {
          for (const c of cells.filter(picked)) (c.classList.contains("del") ? file.dels : file.adds).push(c);
        } else if (cells.some(picked)) {
          flush();
          take(cells[cells.length - 1]);
        }
        continue;
      }
      flush();
      if (picked(row)) take(row);
    }
    flush();
    const blocks = files.map((f) => diffBlock(f.path || f.named, f.lines, f.kept, f.gone)).filter(Boolean);
    if (!blocks.length) return null;
    return { origin: blocks.map((b) => b.origin).join("; "), block: blocks.map((b) => b.block).join("\n\n") };
  }

  // describe returns {origin, block} for a selection in one of PLACES, or
  // null. A selection that runs on into something else is not offered.
  function describe(range, log, entry) {
    const pre = elem(range.startContainer)?.closest(PLACES);
    if (!pre || !log.contains(pre)) return null;
    if (!pre.contains(range.endContainer)) {
      const rest = range.cloneRange();
      rest.setStartAfter(pre);
      if (rest.toString().trim()) return null;
    }
    if (pre.matches(".sheetbody")) return sheet(range, pre);
    const e = entry(pre.closest("article.turn")?.dataset.id);
    if (!e) return null;
    if (pre.matches(".diff")) return preview(range, pre, e);
    const text = trim(inside(range, pre));
    const what = oneLine(e.summary);
    return text ? fenced(e.name + (what ? ": " + what : ""), "", text) : null;
  }

  // terminal is the block for what the terminal library says is selected,
  // without the padding of its cells.
  function terminal(selection) {
    const text = trim(selection.split(/\r?\n/).map((l) => l.replace(/[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/g, "").replace(/\s+$/, "")).join("\n"));
    return text ? fenced("Terminal", "", text) : null;
  }

  global.JanetSelection = { describe, terminal, fenced };
})(window);
