// The forgiving search, for when no row has the words as written. It is
// textfmt.Loose in the terminal: letters in order within one word of the
// text ("cldsnt" in "claude-sonnet"), or one slip ("sonet", "sonnte").
// JanetLoose returns how far text is from the query (0 = as written), or
// -1 when some word matches neither way.
(function (global) {
  "use strict";
  const letter = /\p{L}/u;

  function oneSlip(a, b) {
    if (a.length > b.length) [a, b] = [b, a];
    let i = 0;
    while (i < a.length && a[i] === b[i]) i++;
    const same = (x, y) => a.slice(x).join("") === b.slice(y).join("");
    if (b.length - a.length === 1) return same(i, i + 1);
    if (b.length !== a.length || i === a.length) return false;
    return same(i + 1, i + 1) || (a[i] === b[i + 1] && a[i + 1] === b[i] && same(i + 2, i + 2));
  }

  function cost(token, word) {
    const n = word.length;
    let best = -1;
    const take = (c) => { if (best < 0 || c < best) best = c; };
    // Two letters in order, or one slip in three, would match anything.
    for (let i = 0; n >= 3 && i < token.length; i++) {
      if (token[i] !== word[0] || (i > 0 && letter.test(token[i - 1]))) continue;
      let k = 0, j = i;
      for (; j < token.length && k < n; j++) if (token[j] === word[k]) k++;
      if (k === n && j - i <= 3 * n) take(1 + j - i - n);
    }
    for (let i = 0; n >= 4 && i < token.length; i++) {
      for (const l of [n, n + 1, n - 1]) {
        if (i + l <= token.length && oneSlip(word, token.slice(i, i + l))) take(2);
      }
    }
    return best;
  }

  global.JanetLoose = function (text, query) {
    text = text.toLowerCase();
    const tokens = text.split(" ").map((t) => Array.from(t));
    let total = 0;
    for (const word of query.toLowerCase().split(/\s+/).filter(Boolean)) {
      if (text.includes(word)) continue;
      const found = tokens.map((t) => cost(t, Array.from(word))).filter((c) => c >= 0);
      if (!found.length) return -1;
      total += Math.min(...found);
    }
    return total;
  };
})(window);
