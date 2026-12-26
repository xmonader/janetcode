// Reads a git patch into files and numbered lines. A hunk is read by the
// line counts in its "@@" header, never by prefixes: a removed line that
// starts "-- " shows as "--- " and is not a header. Pure; nothing here
// touches the page. diffcomments.js draws the lines and diffreview.js the
// files.
(function (global) {
  "use strict";

  const HUNK = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;
  const HEADER = /^(old mode|new mode|deleted file mode|new file mode|index|similarity index|dissimilarity index|rename from|rename to|copy from|copy to|---|\+\+\+) |^Binary files /;

  // unquote undoes git's C-style quoting of a name ("a/tab\there"). Octal
  // escapes are UTF-8 bytes.
  function unquote(s) {
    if (s[0] !== '"') return s.replace(/\t$/, "");
    const enc = new TextEncoder();
    const esc = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13 };
    const bytes = [];
    for (let i = 1; i < s.length && s[i] !== '"'; i++) {
      if (s[i] !== "\\") {
        const c = String.fromCodePoint(s.codePointAt(i));
        bytes.push(...enc.encode(c));
        i += c.length - 1;
        continue;
      }
      const oct = /^[0-7]{3}/.exec(s.slice(i + 1, i + 4));
      if (oct) { bytes.push(parseInt(oct[0], 8)); i += 3; continue; }
      i++;
      bytes.push(esc[s[i]] ?? s.charCodeAt(i));
    }
    return new TextDecoder().decode(new Uint8Array(bytes));
  }

  // gitName reads the name off a "diff --git" line, for a file no other
  // header names (a mode change, a binary or empty file). Both sides are
  // then the same name, so an unquoted one with spaces splits in the middle.
  function gitName(s) {
    const rest = s.slice("diff --git ".length);
    if (rest[0] === '"') return unquote(/^"(?:\\.|[^"\\])*"/.exec(rest)?.[0] || rest).slice(2);
    return rest.slice(2, (rest.length - 1) / 2);
  }

  // hash is a 53-bit string hash (cyrb53): enough to notice that a file's
  // diff changed, and it keeps no text.
  function hash(s) {
    let a = 0xdeadbeef, b = 0x41c6ce57;
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i);
      a = Math.imul(a ^ c, 2654435761);
      b = Math.imul(b ^ c, 1597334677);
    }
    a = Math.imul(a ^ (a >>> 16), 2246822507) ^ Math.imul(b ^ (b >>> 13), 3266489909);
    b = Math.imul(b ^ (b >>> 16), 2246822507) ^ Math.imul(a ^ (a >>> 13), 3266489909);
    return (4294967296 * (2097151 & b) + (a >>> 0)).toString(36);
  }

  // parse returns every line, numbered as agent.NumberDiff numbers them (the
  // new side's number, a removed line carrying that of the line after it),
  // and the files with the range of lines each covers. Text before the
  // first file and after the last belongs to none. prefix is where the
  // session's directory sits in the repository.
  function parse(patch, prefix) {
    const lines = patch.split("\n").map((raw, i) => ({ raw, i, k: "", path: "", n: 0, o: 0, hunk: -1 }));
    const files = [];
    let f = null, oldLeft = 0, newLeft = 0, n = 0, o = 0, hunk = -1, blobs = 0;
    const close = (at) => { if (f) f.to = at; f = null; };
    for (let i = 0; i < lines.length; i++) {
      const l = lines[i], s = l.raw;
      if (blobs && !s.startsWith("diff --git ")) {
        // A binary patch is two blocks, each ended by an empty line.
        if (s === "" && !--blobs) close(i + 1);
        continue;
      }
      blobs = 0;
      if (oldLeft > 0 || newLeft > 0) {
        const c = s[0];
        if (c === "\\") { l.k = c; continue; }
        if (s === "") { oldLeft--; newLeft--; continue; }
        if (c === "+" || c === "-" || c === " ") {
          l.k = c;
          l.o = o;
          l.n = n;
          l.hunk = hunk;
          l.path = f.cpath;
          if (c !== "+") { o++; oldLeft--; }
          if (c !== "-") { n++; newLeft--; }
          if (c === "+") f.add++;
          if (c === "-") f.del++;
          if (c !== " " && !f.line) f.line = l.n;
          continue;
        }
        oldLeft = newLeft = 0; // cut short
      }
      if (s.startsWith("diff --git ")) {
        close(i);
        f = { index: files.length, from: i, to: lines.length, old: "", name: "", ref: "", cpath: "", status: "", mode: false, binary: false, hunks: 0, add: 0, del: 0, line: 0, git: s };
        files.push(f);
        continue;
      }
      if (!f) continue;
      if (s[0] === "\\") { l.k = "\\"; continue; }
      const m = HUNK.exec(s);
      if (m) {
        oldLeft = m[2] === undefined ? 1 : Number(m[2]);
        newLeft = m[4] === undefined ? 1 : Number(m[4]);
        o = Number(m[1]);
        // A hunk with no new lines names the line before it.
        n = Number(m[3]) + (m[4] === "0" ? 1 : 0);
        hunk = i;
        f.hunks++;
        continue;
      }
      if (s === "GIT binary patch") { f.binary = true; blobs = 2; continue; }
      if (f.hunks || !HEADER.test(s)) { close(i); continue; }
      if (s.startsWith("new file mode ")) f.status = "new";
      else if (s.startsWith("deleted file mode ")) f.status = "deleted";
      else if (s.startsWith("new mode ")) f.mode = true;
      else if (s.startsWith("rename from ")) { f.status = "renamed"; f.old = unquote(s.slice(12)); }
      else if (s.startsWith("copy from ")) { f.status = "copied"; f.old = unquote(s.slice(10)); }
      else if (s.startsWith("rename to ")) f.name = unquote(s.slice(10));
      else if (s.startsWith("copy to ")) f.name = unquote(s.slice(8));
      else if (s.startsWith("Binary files ")) f.binary = true;
      else if (s.startsWith("--- ") || s.startsWith("+++ ")) {
        const name = unquote(s.slice(4));
        if (name === "/dev/null") continue;
        f.ref = f.name = name.slice(2);
        // A comment names a path as typed: git ends a name holding a
        // space with a tab, and quotes one holding control characters.
        if (s.startsWith("+++ b/")) {
          const p = s.slice(6);
          const rel = p.startsWith(prefix || "") ? p.slice((prefix || "").length) : "";
          f.cpath = /\s/.test(rel) ? "" : rel;
        }
      }
    }
    for (const file of files) {
      if (!file.name) file.name = gitName(file.git);
      // A removed line is named by the line that follows it; with none in
      // the diff there is nothing to name.
      const mine = lines.slice(file.from, file.to);
      const named = new Set(mine.filter((l) => l.n && l.k !== "-").map((l) => l.hunk + ":" + l.n));
      for (const l of mine) l.ok = !!(l.path && l.n && named.has(l.hunk + ":" + l.n));
    }
    return { lines, files };
  }

  global.JanetDiffPatch = { parse, unquote, hash };
})(window);
