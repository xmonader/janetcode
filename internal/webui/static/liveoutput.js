// The last lines of a running command, under its tool card. They arrive as
// "tool_output" events, are kept only here, and go when the call finishes.
// app.js redraws a card whole, so the block is put back after each redraw.
(function (global) {
  global.JanetLiveOutput = function ({ nodes, stick, follow }) {
    // text, and the most rows shown so far: the block only grows, so the
    // thread below it does not jump.
    const latest = new Map();

    function paint(n, id) {
      const card = n.querySelector(".tool"), v = latest.get(id);
      if (!card || !v) return;
      let pre = card.querySelector(".live-out");
      if (!pre) {
        pre = document.createElement("pre");
        pre.className = "live-out";
        pre.dataset.testid = "live-output";
        // A screen reader is not read every update.
        pre.setAttribute("aria-live", "off");
        card.appendChild(pre);
      }
      const room = window.innerHeight < 560 ? 3 : 5;
      const lines = v.text.split("\n").slice(-room);
      v.rows = Math.max(v.rows, lines.length);
      while (lines.length < Math.min(v.rows, room)) lines.push("");
      // A trailing empty line takes no height without something after it.
      pre.textContent = lines.join("\n") + "\u200b";
    }

    return {
      update({ id, text }) {
        const n = nodes.get(id);
        if (!n) return;
        const was = stick();
        latest.set(id, { text, rows: latest.has(id) ? latest.get(id).rows : 0 });
        paint(n, id);
        follow(was);
      },
      attach(n, e) {
        if (e.done || !e.running) latest.delete(e.id);
        else paint(n, e.id);
      },
      clear() { latest.clear(); },
    };
  };
})(window);
