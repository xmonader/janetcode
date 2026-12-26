// The turn rail: one mark beside the transcript for each prompt. Hover or
// focus shows its first line, a click jumps to it, and the one being read
// is marked; p and n step between prompts (app.js). Cheap with hundreds
// of turns: marks are rebuilt only when the set of prompts changes, and a
// scroll measures a handful of prompts, not all of them.
(function (global) {
  "use strict";
  global.JanetTurnRail = function ({ log, scroller }) {
    const rail = document.getElementById("turn-rail");
    const tip = document.getElementById("turn-tip");
    const MIN = 3; // fewer prompts need no map
    let turns = [];
    let marks = [];
    let current = -1;
    // held is a jump's target, kept while the reader stays there: the last
    // prompts cannot scroll to the top, and must still be steppable.
    let held = null;

    const firstLine = (turn) => {
      const line = (turn.querySelector(".bubble")?.textContent || "").trim().split("\n")[0];
      return line.length > 100 ? line.slice(0, 99) + "…" : line;
    };
    // top is how far below the view's top edge a prompt starts.
    const top = (i) => turns[i].getBoundingClientRect().top - scroller().getBoundingClientRect().top;

    // at is the last prompt starting at or above the reading line.
    function at() {
      const view = scroller();
      if (held && held.scroll === view.scrollTop) return held.i;
      held = null;
      let lo = 0, hi = turns.length - 1, found = turns.length ? 0 : -1;
      while (lo <= hi) {
        const mid = (lo + hi) >> 1;
        if (top(mid) <= 48) { found = mid; lo = mid + 1; }
        else hi = mid - 1;
      }
      // On the tail the last prompt in sight is the one being read.
      if (view.scrollTop > 0 && view.scrollHeight - view.scrollTop - view.clientHeight < 4) {
        while (found < turns.length - 1 && top(found + 1) < view.clientHeight / 2) found++;
      }
      return found;
    }

    function mark() {
      const i = at();
      if (i !== current) {
        marks[current]?.removeAttribute("aria-current");
        current = i;
      }
      const m = marks[i];
      if (!m) return;
      m.setAttribute("aria-current", "true");
      if (!rail.contains(document.activeElement)) rove(m);
      // Keep it in sight in a rail too short for every mark.
      if (m.offsetTop < rail.scrollTop) rail.scrollTop = m.offsetTop;
      else if (m.offsetTop + m.offsetHeight > rail.scrollTop + rail.clientHeight) rail.scrollTop = m.offsetTop + m.offsetHeight - rail.clientHeight;
    }

    // One tab stop for the rail; the arrows walk it.
    let stop = null;
    function rove(m) {
      if (stop) stop.tabIndex = -1;
      stop = m;
      m.tabIndex = 0;
    }

    function build() {
      const next = [...log.querySelectorAll(":scope > article.turn.you")];
      if (next.length !== turns.length || next.some((t, i) => t !== turns[i])) {
        const focused = marks.indexOf(document.activeElement);
        turns = next;
        held = null;
        current = -1;
        stop = null;
        hideTip();
        marks = turns.map((turn, i) => {
          const b = document.createElement("button");
          b.type = "button";
          b.tabIndex = -1;
          b.dataset.i = i;
          b.setAttribute("aria-label", "Prompt " + (i + 1) + " of " + turns.length + ": " + firstLine(turn));
          return b;
        });
        rail.replaceChildren(...marks);
        rail.hidden = turns.length < MIN;
        if (marks[focused]) { rove(marks[focused]); marks[focused].focus(); }
      }
      mark();
    }

    function jump(i) {
      const view = scroller();
      if (!turns[i]) return;
      view.scrollTop += top(i) - 12;
      held = { i, scroll: view.scrollTop };
      mark();
    }

    // step goes a prompt back (-1) or on (1). Back from the middle of a
    // reply lands on the prompt that asked for it first.
    function step(by) {
      const i = at();
      if (i < 0) return;
      if (by < 0 && !held && top(i) < -4) { jump(i); return; }
      if (by > 0 && !held && top(i) > 48) { jump(i); return; }
      jump(Math.min(turns.length - 1, Math.max(0, i + by)));
    }

    function showTip(m) {
      const turn = turns[Number(m.dataset.i)];
      if (!turn) return;
      tip.textContent = firstLine(turn);
      tip.hidden = false;
      const r = m.getBoundingClientRect();
      tip.style.left = r.right + 6 + "px";
      tip.style.top = Math.max(8, Math.min(window.innerHeight - tip.offsetHeight - 8, r.top + r.height / 2 - tip.offsetHeight / 2)) + "px";
    }
    function hideTip() { tip.hidden = true; }

    rail.addEventListener("click", (ev) => {
      const b = ev.target.closest("button");
      if (b) jump(Number(b.dataset.i));
    });
    rail.addEventListener("mouseover", (ev) => { const b = ev.target.closest("button"); if (b) showTip(b); });
    rail.addEventListener("mouseleave", hideTip);
    rail.addEventListener("focusin", (ev) => { rove(ev.target); showTip(ev.target); });
    rail.addEventListener("focusout", hideTip);
    rail.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") { hideTip(); return; }
      const i = marks.indexOf(ev.target);
      const to = { ArrowUp: i - 1, ArrowDown: i + 1, Home: 0, End: marks.length - 1 }[ev.key];
      if (to === undefined) return;
      ev.preventDefault();
      marks[to]?.focus();
    });

    // Streaming changes the log many times a frame; look once.
    let queued = false;
    function soon() {
      if (queued) return;
      queued = true;
      requestAnimationFrame(() => { queued = false; build(); });
    }
    new MutationObserver(soon).observe(log, { childList: true });
    scroller().addEventListener("scroll", soon, { passive: true });
    return { step };
  };
})(window);
