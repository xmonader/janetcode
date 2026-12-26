// Quote a reply: text selected inside one assistant reply gets a "Quote"
// button beside it, which puts it into the composer as a "> " block at the
// cursor, keeping the draft. Text selected in tool output or a diff gets
// "Add to prompt" the same way (selection.js says what goes in), as does the
// terminal's selection (terminal.js); a big one goes in as a paste chip. The
// button follows the selection however it was made (mouse, keys, touch
// handles) and goes when the selection does; Alt+A presses it. Only the
// selection's text is read and inserted, never its HTML.
(function (global) {
  "use strict";
  global.JanetQuote = function ({ log, entry, input, announce, paste, showChat }) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "quote-btn";
    btn.hidden = true;
    document.body.appendChild(btn);
    let held = null;

    // What the button says and does with what is selected.
    function label(s) {
      const name = s.quote ? "Quote" : "Add to prompt";
      if (btn.textContent === name) return;
      btn.textContent = name;
      btn.title = (s.quote ? "Quote the selection in your message" : "Add the selection to your message") + " (Alt+A)";
    }

    const reply = (node) => {
      const md = (node && node.nodeType === 1 ? node : node?.parentElement)?.closest(".md");
      const turn = md && log.contains(md) && md.closest("article.turn");
      return turn && entry(turn.dataset.id)?.kind === "assistant" ? md : null;
    };
    function selected() {
      const sel = document.getSelection();
      if (!sel || sel.isCollapsed || !sel.rangeCount) return null;
      const range = sel.getRangeAt(0);
      const md = reply(sel.anchorNode);
      if (md) {
        if (md !== reply(sel.focusNode)) return null;
        const text = sel.toString().replace(/^\n+|\s+$/g, "");
        return text ? { quote: text, range } : null;
      }
      const found = JanetSelection.describe(range, log, entry);
      return found && { ...found, range };
    }
    function hide() {
      held = null;
      btn.hidden = true;
    }
    function place() {
      const s = selected();
      if (!s) { hide(); return; }
      const rects = s.range.getClientRects();
      const end = rects[rects.length - 1] || s.range.getBoundingClientRect();
      const view = document.getElementById("chat-view").getBoundingClientRect();
      // All of it scrolled out of sight: no button floating over the composer.
      const all = s.range.getBoundingClientRect();
      if (all.bottom < view.top || all.top > view.bottom) { btn.hidden = true; return; }
      const fresh = btn.hidden;
      held = s;
      label(s);
      btn.hidden = false;
      // Under the selection, where a phone's own menu (above it) is not.
      // Set through the CSSOM, which a style-src policy does not block.
      const below = end.bottom + 8;
      // A selection that runs past the window keeps the button inside it.
      const top = below + btn.offsetHeight > view.bottom ? end.top - btn.offsetHeight - 8 : below;
      btn.style.top = Math.max(view.top, Math.min(top, view.bottom - btn.offsetHeight - 8)) + "px";
      btn.style.left = Math.max(8, Math.min(end.right - btn.offsetWidth / 2, window.innerWidth - btn.offsetWidth - 8)) + "px";
      if (fresh) announce(`Press Tab for the ${btn.textContent} button`);
    }
    let frame = 0;
    const later = () => { cancelAnimationFrame(frame); frame = requestAnimationFrame(place); };

    // put inserts text at the cursor, on lines of its own, without replacing
    // what the composer has selected. From the terminal tab the composer is
    // out of sight, so the chat comes back first.
    function put(text) {
      showChat();
      const at = input.selectionEnd ?? input.value.length;
      const before = input.value.slice(0, at), after = input.value.slice(at);
      const lead = !before || before.endsWith("\n\n") ? "" : before.endsWith("\n") ? "\n" : "\n\n";
      const tail = after.startsWith("\n\n") ? "" : after.startsWith("\n") ? "\n" : "\n\n";
      document.getSelection().removeAllRanges();
      hide();
      paste.replace(at, at, lead + text + tail);
    }
    const add = ({ origin, block }) => put(paste.shrink(block, false, origin.length > 48 ? origin.slice(0, 47) + "…" : origin));
    function take(s) {
      if (!s) return;
      if (s.quote) put(s.quote.split("\n").map((l) => (l ? "> " + l : ">")).join("\n"));
      else add(s);
    }

    // Pressing the button must not first collapse the selection.
    btn.addEventListener("pointerdown", (ev) => ev.preventDefault());
    btn.addEventListener("click", () => take(held));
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
      // By the key's place: with Alt, some layouts type another letter.
      if (ev.altKey && !ev.ctrlKey && !ev.metaKey && !ev.shiftKey && ev.code === "KeyA") {
        const s = selected();
        if (s) {
          ev.preventDefault();
          take(s);
        }
        return;
      }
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
    return { terminal: (text) => { const found = JanetSelection.terminal(text); if (found) add(found); } };
  };
})(window);
