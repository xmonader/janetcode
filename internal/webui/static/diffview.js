// How a /diff sheet is laid out: unified or side by side (remembered in
// this browser), which removed line answers which added one, and the words
// that differ between the two. diffcomments.js draws the rows; nothing
// here touches the page.
(function (global) {
  "use strict";
  const KEY = "janetcode-diff-view";
  // Narrower than this, two columns of code are too thin to read.
  const MIN_SPLIT = 600;

  const split = () => { try { return localStorage.getItem(KEY) === "split"; } catch (_) { return false; } };
  const setSplit = (on) => { try { localStorage.setItem(KEY, on ? "split" : "unified"); } catch (_) {} };

  const tokens = (s) => s.match(/[\p{L}\p{N}_]+|\s+|[^\p{L}\p{N}_\s]/gu) || [];

  // words compares two lines word by word and returns each as a list of
  // [text, changed] runs, or null when marking would say nothing: the
  // lines share too little, or are too long to compare cheaply.
  function words(a, b) {
    const x = tokens(a), y = tokens(b);
    if (!x.length || !y.length || x.length * y.length > 40000) return null;
    // Longest common subsequence, filled from the ends.
    const w = y.length + 1;
    const len = new Uint16Array((x.length + 1) * w);
    for (let i = x.length - 1; i >= 0; i--) {
      for (let j = y.length - 1; j >= 0; j--) {
        len[i * w + j] = x[i] === y[j] ? len[(i + 1) * w + j + 1] + 1 : Math.max(len[(i + 1) * w + j], len[i * w + j + 1]);
      }
    }
    const keptX = new Array(x.length).fill(false), keptY = new Array(y.length).fill(false);
    let shared = 0;
    for (let i = 0, j = 0; i < x.length && j < y.length;) {
      if (x[i] === y[j]) {
        keptX[i] = keptY[j] = true;
        if (x[i].trim()) shared += x[i].length;
        i++; j++;
      } else if (len[(i + 1) * w + j] >= len[i * w + j + 1]) i++;
      else j++;
    }
    if (shared * 4 < Math.min(a.trim().length, b.trim().length)) return null;
    const runs = (t, kept) => t.reduce((out, s, i) => {
      const last = out[out.length - 1];
      if (last && last[1] === !kept[i]) last[0] += s;
      else out.push([s, !kept[i]]);
      return out;
    }, []);
    return [runs(x, keptX), runs(y, keptY)];
  }

  // layout turns parsed patch lines into side-by-side rows, {full} across
  // both columns or {old, new}, and gives each changed line that has a
  // counterpart its word runs. A line's k is "-", "+", " " or "\" inside a
  // hunk and "" elsewhere.
  function layout(lines) {
    const rows = [];
    let dels = [], adds = [], notes = [];
    const flush = () => {
      for (let i = 0; i < Math.max(dels.length, adds.length); i++) {
        const a = dels[i], b = adds[i];
        if (a && b) {
          const m = words(a.raw.slice(1), b.raw.slice(1));
          if (m) [a.runs, b.runs] = m;
        }
        rows.push({ old: a || null, new: b || null });
      }
      rows.push(...notes);
      dels = []; adds = []; notes = [];
    };
    for (const l of lines) {
      if (l.k === "-") { if (adds.length) flush(); dels.push(l); }
      else if (l.k === "+") adds.push(l);
      else if (l.k === "\\") notes.push({ full: l });
      else {
        flush();
        rows.push(l.k === " " ? { old: l, new: l } : { full: l });
      }
    }
    flush();
    return rows;
  }

  global.JanetDiffView = { MIN_SPLIT, split, setSplit, words, layout };
})(window);
