// Quote a reply: text selected inside one assistant reply gets a "Quote"
// button beside it, which puts it into the composer as a "> " block at the
// cursor, keeping the draft. It follows the selection however it was made
// (mouse, keys, touch handles) and goes when the selection does. Only the
// selection's text is read and inserted, never its HTML.
(function (global) {
  "use strict";
  global.JanetQuote = function ({ log, entry, input, announce }) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "quote-btn";
    btn.textContent = "Quote";
    btn.title = "Quote the selection in your message";
    btn.hidden = true;
    document.body.appendChild(btn);
    let held = "";

    const reply = (node) => {
      const md = (node && node.nodeType === 1 ? node : node?.parentElement)?.closest(".md");
      const turn = md && log.contains(md) && md.closest("article.turn");
      return turn && entry(turn.dataset.id)?.kind === "assistant" ? md : null;
    };
    function selected() {
      const sel = document.getSelection();
      if (!sel || sel.isCollapsed || !sel.rangeCount) return null;
      const md = reply(sel.anchorNode);
      if (!md || md !== reply(sel.focusNode)) return null;
      const text = sel.toString().replace(/^\n+|\s+$/g, "");
      return text ? { text, range: sel.getRangeAt(0) } : null;
    }
    function hide() {
      held = "";
      btn.hidden = true;
    }
    function place() {
      const s = selected();
      if (!s) { hide(); return; }
      const rects = s.range.getClientRects();
      const end = rects[rects.length - 1] || s.range.getBoundingClientRect();
      const view = document.getElementById("chat-view").getBoundingClientRect();
      // Scrolled out of sight: no button floating over the composer.
      if (end.bottom < view.top || end.top > view.bottom) { btn.hidden = true; return; }
      const fresh = btn.hidden;
      held = s.text;
      btn.hidden = false;
      // Under the selection, where a phone's own menu (above it) is not.
      // Set through the CSSOM, which a style-src policy does not block.
      const below = end.bottom + 8;
      btn.style.top = (below + btn.offsetHeight > view.bottom ? Math.max(view.top, end.top - btn.offsetHeight - 8) : below) + "px";
      btn.style.left = Math.max(8, Math.min(end.right - btn.offsetWidth / 2, window.innerWidth - btn.offsetWidth - 8)) + "px";
      if (fresh) announce("Press Tab for the Quote button");
    }
    let frame = 0;
    const later = () => { cancelAnimationFrame(frame); frame = requestAnimationFrame(place); };

    function quote() {
      if (!held) return;
      const block = held.split("\n").map((l) => (l ? "> " + l : ">")).join("\n");
      // At the cursor, without replacing what the composer has selected.
      const at = input.selectionEnd ?? input.value.length;
      const before = input.value.slice(0, at), after = input.value.slice(at);
      const lead = !before || before.endsWith("\n\n") ? "" : before.endsWith("\n") ? "\n" : "\n\n";
      const tail = after.startsWith("\n\n") ? "" : after.startsWith("\n") ? "\n" : "\n\n";
      input.value = before + lead + block + tail + after;
      const cursor = before.length + lead.length + block.length + tail.length;
      document.getSelection().removeAllRanges();
      hide();
      input.focus();
      input.setSelectionRange(cursor, cursor);
      input.dispatchEvent(new Event("input"));
    }

    // Pressing the button must not first collapse the selection.
    btn.addEventListener("pointerdown", (ev) => ev.preventDefault());
    btn.addEventListener("click", quote);
    document.addEventListener("selectionchange", () => {
      // The keyboard on its way to the button can clear the selection.
      if (document.activeElement !== btn) later();
    });
    document.getElementById("chat-view").addEventListener("scroll", () => { if (held) later(); }, { passive: true });
    window.addEventListener("resize", () => { if (held) later(); });
    // A reply redrawn under the selection takes the selection with it.
    new MutationObserver(() => { if (held) later(); }).observe(log, { childList: true, subtree: true });
    btn.addEventListener("blur", () => later());
    document.addEventListener("keydown", (ev) => {
      if (btn.hidden) return;
      const at = document.activeElement;
      // The button sits at the end of the page; Tab goes to it from the
      // reply rather than walking the whole thread.
      if (ev.key === "Tab" && !ev.shiftKey && at !== btn && !at?.matches("textarea, input, select")) {
        ev.preventDefault();
        btn.focus();
      } else if (ev.key === "Escape" && at === btn) {
        ev.preventDefault();
        ev.stopImmediatePropagation();
        document.getSelection().removeAllRanges();
        hide();
      }
    }, true);
  };
})(window);
