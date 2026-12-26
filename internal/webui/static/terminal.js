// The terminal tab: xterm.js over a websocket bridged to a pty in the
// session's directory. Built once, kept across view switches; the shell
// dies with the socket, so leaving the view and coming back starts clean
// only if the socket actually dropped.
(function (global) {
  "use strict";

  // JanetTerminal draws into termView and returns what app.js needs: show
  // and hide for the view ring, restyle for a theme change. query names the
  // page's client when the browser's cookie does not (control.js); add takes
  // the selected text to the prompt.
  global.JanetTerminal = function (termView, query, { add, announce } = {}) {
    let term = null;
    let termFit = null;
    let termWS = null;
    // A paste arrives from xterm as one string. The server takes messages up
    // to 1 MiB and JSON writes a control character as six bytes, so a long
    // one goes in pieces, never cut between the halves of a surrogate pair.
    const PIECE = 128 * 1024;
    function sendInput(ws, text) {
      for (let i = 0; i < text.length;) {
        let end = Math.min(i + PIECE, text.length);
        if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--;
        ws.send(JSON.stringify({ type: "in", data: text.slice(i, end) }));
        i = end;
      }
    }
    const addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "term-add";
    addBtn.textContent = "Add to prompt";
    addBtn.title = "Add the selection to your message (Alt+A)";
    addBtn.hidden = true;
    addBtn.addEventListener("pointerdown", (ev) => ev.preventDefault());
    addBtn.addEventListener("click", () => take(term));
    function take(t) {
      const text = t?.getSelection();
      if (!text) return;
      t.clearSelection();
      add(text);
    }
    // xterm selects with the mouse only. Alt+Shift+Up and Down select whole
    // lines from the cursor's for the keyboard.
    let from = 0, to = 0;
    function selectLines(t, step) {
      const buf = t.buffer.active;
      if (!t.hasSelection()) from = to = buf.baseY + buf.cursorY;
      else to = Math.max(0, Math.min(to + step, buf.length - 1));
      t.selectLines(Math.min(from, to), Math.max(from, to));
      if (to < buf.viewportY || to >= buf.viewportY + t.rows) t.scrollToLine(to);
      const n = Math.abs(to - from) + 1;
      announce(n + (n === 1 ? " line" : " lines") + " selected. Alt+A adds to the prompt.");
    }
    function keys(t, ev) {
      if (ev.type !== "keydown" || !ev.altKey || ev.ctrlKey || ev.metaKey) return true;
      if (!ev.shiftKey && ev.code === "KeyA" && t.hasSelection()) take(t);
      else if (ev.shiftKey && (ev.key === "ArrowUp" || ev.key === "ArrowDown")) selectLines(t, ev.key === "ArrowUp" ? -1 : 1);
      else return true;
      ev.preventDefault();
      return false;
    }
    function termTheme() {
      const dark = document.documentElement.dataset.theme === "dark";
      return dark ? {
        background: "#161618",
        foreground: "rgba(255,255,255,0.9)",
        cursor: "#0a84ff",
        selectionBackground: "#2f3b52",
      } : {
        background: "#ffffff",
        foreground: "#1d1d1f",
        cursor: "#0071e3",
        selectionBackground: "#cfe3fb",
      };
    }
    function fitTerm() {
      if (!termFit || termView.clientHeight < 40) return;
      termFit.fit();
      if (termWS && termWS.readyState === WebSocket.OPEN) {
        termWS.send(JSON.stringify({ type: "resize", rows: term.rows, cols: term.cols }));
      }
    }
    function ensureTerminal() {
      if (term && termWS && termWS.readyState === WebSocket.OPEN) {
        term.options.theme = termTheme();
        fitTerm();
        term.focus();
        return;
      }
      // Still opening: its open handler wires this terminal up. Starting
      // another here left two sockets on one closure, so the first one's
      // open handler bound keystrokes to the second terminal a second
      // time, every key went to the shell twice, and the first socket's
      // shell was never closed.
      if (term && termWS && termWS.readyState === WebSocket.CONNECTING) {
        term.options.theme = termTheme();
        return;
      }
      if (termWS) termWS.close();
      if (term) {
        term.dispose();
        term = null;
        termFit = null;
      }
      // xterm measures an actual family. A CSS variable name makes the cell
      // width disagree with the glyphs, so a prompt and an ls land on one row.
      term = new Terminal({
        fontFamily: '"JetBrains Mono", ui-monospace, monospace',
        fontSize: 14,
        lineHeight: 1.2,
        cursorBlink: true,
        theme: termTheme(),
      });
      termFit = new FitAddon.FitAddon();
      term.loadAddon(termFit);
      term.open(termView);
      termView.appendChild(addBtn);
      addBtn.hidden = true;
      const made = term;
      made.onSelectionChange(() => { addBtn.hidden = !made.hasSelection(); });
      made.attachCustomKeyEventHandler((ev) => keys(made, ev));
      const proto = location.protocol === "https:" ? "wss" : "ws";
      // Each handler talks to its own socket and terminal, and one that is
      // no longer current does nothing.
      const ws = new WebSocket(`${proto}://${location.host}${JanetPath("/api/term")}${query || ""}`);
      const t = term;
      termWS = ws;
      ws.onmessage = (ev) => {
        if (ws !== termWS) return;
        try {
          const m = JSON.parse(ev.data);
          if (m.type === "out") t.write(m.data);
        } catch (_) {}
      };
      let opened = false;
      ws.onopen = () => {
        opened = true;
        if (ws !== termWS) { ws.close(); return; }
        t.onData((d) => ws.readyState === WebSocket.OPEN && sendInput(ws, d));
        document.fonts.ready.then(fitTerm);
        fitTerm();
        new ResizeObserver(() => fitTerm()).observe(termView);
        t.focus();
      };
      // A shell whose server went away used to sit on its last prompt,
      // taking keystrokes that went nowhere.
      ws.onclose = (ev) => {
        if (ws !== termWS || term !== t) return;
        // A refused upgrade reaches the page as a close with no reason, so
        // the line names what refuses one. A reason comes from the server.
        const why = !opened ? "no terminal: this page does not control the session, or janetcode is not running"
          : ev && ev.reason ? "disconnected: " + ev.reason : "disconnected: the shell ended";
        t.write("\r\n\x1b[2m[" + why + ". Open the Terminal tab again for a new one]\x1b[0m\r\n");
      };
    }

    return {
      show() {
        termView.hidden = false;
        ensureTerminal();
        requestAnimationFrame(() => fitTerm());
      },
      hide() { termView.hidden = true; },
      restyle() { if (term) term.options.theme = termTheme(); },
    };
  };
})(window);
