// The composer: file chips, send, history (the up arrow), @-file
// autocomplete, the unsent-draft store, auto-grow, the slash menu and every
// key the textarea answers. Shared state: S.running (Ctrl+Enter steers a
// running turn), S.pageSession (the draft's key), S.commands (the slash
// menu's source), S.lastPrompt (what the retry button resends) and
// S.connected (the connect gate). Everything else here is private. app.js uses the returned helpers: attachments add
// mentions, the boot restores the draft, the palette focuses the input.
(function (global) {
  "use strict";
  global.JanetComposer = function ({ S, esc, icon, post, input, form, openConnect, paste }) {
    const ac = document.getElementById("ac");
    let acItems = [];
    let acIdx = 0;
    let acStart = -1;
    let acTimer = 0;
    const chips = [];
    const chipsEl = document.getElementById("chips");
    function paintChips() {
      if (!chips.length) { chipsEl.hidden = true; chipsEl.innerHTML = ""; return; }
      chipsEl.hidden = false;
      chipsEl.innerHTML = chips.map((p, i) =>
        `<span class="file-chip">${esc(p.split("/").pop())}<button type="button" data-chip="${i}" aria-label="Remove">${icon("x")}</button></span>`
      ).join("");
    }
    chipsEl.addEventListener("click", (ev) => {
      const b = ev.target.closest("[data-chip]");
      if (!b) return;
      chips.splice(Number(b.dataset.chip), 1);
      paintChips();
    });
    // composed is what a send carries: the file mentions, then the box with
    // its pastes put back. plain says it starts with "/" or "!" only
    // because a paste did: that is a prompt, not a command.
    function composed() {
      const typed = input.value.trim();
      const mentions = chips.map(mentionOf).join(" ");
      const box = [mentions, typed].filter(Boolean).join("\n");
      const text = paste.expand(box);
      return { text, typed: box, plain: COMMAND.test(text) && !COMMAND.test(box) };
    }
    const COMMAND = /^\s*[\/!]/;
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      if (!slashEl.hidden) { acceptSlash(); return; }
      paste.done();
      const { text, typed, plain } = composed();
      if (!text.trim()) return;
      const command = !plain && text.startsWith("/");
      if (!S.connected && !command) {
        // Keep what they typed: it sends once a provider is connected.
        openConnect("Connect a provider first. Your message is still in the composer.");
        return;
      }
      const draft = input.value, attached = chips.slice();
      input.value = "";
      hist.idx = -1;
      saveDraft();
      chips.length = 0;
      paintChips();
      resize();
      acHide();
      hideSlash();
      const body = plain ? { text, plain } : { text };
      // What was typed, told apart from what was pasted.
      if (typed !== text) body.typed = typed;
      const ok = await post("/api/prompt", body);
      // Recorded after the answer: a message holding a credential is not
      // written down until the user has said how it goes, and then only as
      // body.sent has it.
      if (ok || !body.held) {
        histPush(body.sent || text, plain);
        if (!command) { S.lastPrompt = body.sent || text; S.lastPlain = plain; S.lastTyped = body.held ? undefined : body.typed; }
      }
      if (!ok) {
        // Not sent: put it back rather than let it vanish. post has already
        // said why in the status line. A held one is not saved as a draft.
        if (body.held) input.value = input.value ? draft + "\n\n" + input.value : draft;
        else if (!input.value) { input.value = draft; saveDraft(); }
        if (!chips.length) chips.push(...attached);
        paintChips();
        resize();
        input.focus();
      }
    });

    // Composer history: the prompts this browser has sent, recalled with
    // ↑ like the terminal's. The draft you had half-typed comes back on ↓
    // past the oldest entry.
    const hist = {
      items: JSON.parse(localStorage.getItem("janetcode-hist") || "[]"),
      idx: -1,
      draft: "",
    };
    // An entry marked PLAIN was a paste that starts like a command: it comes
    // back as a chip, so sending it again is still a prompt.
    const PLAIN = "\u2063";
    function recalled(item) {
      return item.startsWith(PLAIN) ? paste.shrink(item.slice(1), true) : item;
    }
    function histPush(text, plain) {
      if (plain) text = PLAIN + text;
      if (!text || hist.items[hist.items.length - 1] === text) return;
      hist.items.push(text);
      if (hist.items.length > 200) hist.items.shift();
      try {
        localStorage.setItem("janetcode-hist", JSON.stringify(hist.items));
      } catch (_) {}
      hist.idx = -1;
    }
    // A path with a space in it is mentioned quoted, @"my notes.md", the
    // form the server's mention parser reads; bare it never attached.
    function mentionOf(p) {
      return /\s/.test(p) ? '@"' + p + '"' : "@" + p;
    }
    function acWord() {
      const pos = input.selectionStart;
      const before = input.value.slice(0, pos);
      const q = before.match(/(^|\s)@"([^"\n]*)$/);
      if (q) return { start: pos - q[2].length - 1, partial: q[2], quoted: true };
      const m = before.match(/(^|\s)@([^\s@"]*)$/);
      if (!m) return null;
      return { start: pos - m[2].length, partial: m[2], quoted: false };
    }
    function acHide() { ac.hidden = true; acItems = []; acStart = -1; }
    function acDraw() {
      ac.innerHTML = acItems.map((p, i) => {
        const dir = p.endsWith("/");
        return `<div class="${i === acIdx ? "on" : ""}" data-i="${i}">${dir ? "▸ " : ""}${esc(p)}</div>`;
      }).join("") || `<div class="ac-hint">no matches</div>`;
    }
    async function acRefresh() {
      const w = acWord();
      if (!w) { acHide(); return; }
      acStart = w.start;
      try {
        const items = await (await fetch("/api/complete?q=" + encodeURIComponent(w.partial))).json();
        if (acWord()?.partial !== w.partial) return;
        acItems = items || [];
        acIdx = 0;
        if (!acItems.length) { acHide(); return; }
        ac.hidden = false;
        acDraw();
      } catch (_) { acHide(); }
    }
    function acAccept() {
      const w = acWord();
      const p = acItems[acIdx];
      if (!w || !p) return;
      const tail = input.value.slice(input.selectionStart);
      const dir = p.endsWith("/");
      let text = p;
      // A directory's quote stays open so the path can go on.
      if (w.quoted || /\s/.test(p)) text = '"' + p + (dir ? "" : '"');
      const sep = dir ? "" : " ";
      input.value = input.value.slice(0, acStart) + text + sep + tail;
      input.selectionStart = input.selectionEnd = acStart + text.length + sep.length;
      acHide();
      resize();
      input.focus();
    }
    // The unsent prompt survives a reload or a closed tab. A session switch
    // or a send clears it; storage that throws just means no draft.
    // Drafts are per session: the key carries the session id. The old
    // global key is migrated into the first session that loads.
    const LEGACY_DRAFT_KEY = "janetcode-draft";
    const draftKey = () => LEGACY_DRAFT_KEY + (S.pageSession ? ":" + S.pageSession : "");
    function saveDraft() {
      try {
        if (input.value) localStorage.setItem(draftKey(), input.value);
        else localStorage.removeItem(draftKey());
      } catch (_) {}
      paste.save(draftKey() + ":pastes");
    }
    function restoreDraft() {
      try {
        let d = localStorage.getItem(draftKey());
        if (!d && S.pageSession) {
          d = localStorage.getItem(LEGACY_DRAFT_KEY);
          if (d) { localStorage.setItem(draftKey(), d); localStorage.removeItem(LEGACY_DRAFT_KEY); }
        }
        if (d && !input.value) { input.value = paste.restore(draftKey() + ":pastes", d); resize(); }
      } catch (_) {}
    }
    // Where on the screen the line holding position i starts. A textarea
    // will not say, so a hidden copy of it with the same wrapping does.
    let mirror = null;
    function rowTop(i) {
      if (!mirror) {
        mirror = document.createElement("div");
        mirror.setAttribute("aria-hidden", "true");
        document.body.appendChild(mirror);
      }
      const cs = getComputedStyle(input);
      for (const p of ["font", "letterSpacing", "wordSpacing", "lineHeight", "padding", "textIndent", "textTransform", "tabSize", "wordBreak", "overflowWrap"]) mirror.style[p] = cs[p];
      Object.assign(mirror.style, { position: "absolute", visibility: "hidden", left: "-9999px", top: "0", boxSizing: "border-box", border: "0", whiteSpace: "pre-wrap", width: input.clientWidth + "px" });
      const rest = document.createElement("span");
      rest.textContent = input.value.slice(i) || ".";
      mirror.replaceChildren(input.value.slice(0, i), rest);
      return rest.offsetTop;
    }
    // Up recalls only from the first line and Down only from the last, a
    // soft-wrapped line counting as one; anywhere else they move the caret.
    function atEdge(up) {
      const pos = input.selectionStart;
      if (pos !== input.selectionEnd) return false;
      if ((up ? input.value.slice(0, pos) : input.value.slice(pos)).includes("\n")) return false;
      return rowTop(pos) === rowTop(up ? 0 : input.value.length);
    }
    input.addEventListener("input", () => {
      // An edited recall is the user's own draft: Down must not replace it.
      hist.idx = -1;
      saveDraft();
      resize();
      slashIdx = 0;
      drawSlash();
      clearTimeout(acTimer);
      acTimer = setTimeout(acRefresh, 120);
    });
    ac.addEventListener("click", (ev) => {
      const d = ev.target.closest("[data-i]");
      if (!d) return;
      acIdx = Number(d.dataset.i);
      acAccept();
    });
    document.addEventListener("click", (ev) => {
      if (!ac.hidden && !ev.target.closest("#composer")) acHide();
    });

    function resize() {
      input.style.height = "auto";
      input.style.height = Math.min(input.scrollHeight, 140) + "px";
      paste.paint();
    }
    const slashEl = document.getElementById("slash");
    let slashItems = [];
    let slashIdx = 0;
    function hideSlash() { slashEl.hidden = true; slashItems = []; }
    function slashQuery() {
      const v = input.value;
      if (!v.startsWith("/") || /[\s\n]/.test(v)) return null;
      return v.toLowerCase();
    }
    function drawSlash() {
      const q = slashQuery();
      if (q == null) { hideSlash(); return; }
      acHide();
      // A bare "/" lists the everyday commands; a letter searches them all.
      // The server sends the everyday ones first, so each tier below keeps
      // them ahead of the rest.
      let more = 0;
      if (q === "/") {
        slashItems = S.commands.filter((c) => c.rank);
        more = S.commands.length - slashItems.length;
      } else {
        slashItems = rankSlash(S.commands, q).slice(0, 8);
      }
      slashIdx = Math.min(slashIdx, Math.max(slashItems.length - 1, 0));
      if (!slashItems.length) { hideSlash(); return; }
      slashEl.hidden = false;
      slashEl.innerHTML = slashItems.map((c, i) =>
        `<div class="${i === slashIdx ? "on" : ""}" data-i="${i}"><span class="name">${esc(c.name)}</span><span>${esc(c.short || c.help || "")}</span></div>`
      ).join("") + (more ? `<div class="slash-more">${more} more: type to search, or /help all</div>` : "");
      const on = slashEl.querySelector(".on");
      if (on) on.scrollIntoView({ block: "nearest" });
    }
    // Best first: the name typed in full, names that start with it, commands
    // the word is about ("/errors" is /lsp), names holding its letters in
    // order, then descriptions that mention it.
    function rankSlash(commands, q) {
      const bare = q.slice(1);
      const tier = (c) => {
        const n = (c.name || "").toLowerCase();
        if (n === q) return 0;
        if (n.startsWith(q)) return 1;
        if ((c.words || []).includes(bare)) return 2;
        let i = 0;
        for (const ch of n.slice(1)) if (ch === bare[i] && ++i === bare.length) return 3;
        return (c.help || "").toLowerCase().includes(bare) ? 4 : -1;
      };
      return commands.map((c) => [tier(c), c]).filter((t) => t[0] >= 0).sort((a, b) => a[0] - b[0]).map((t) => t[1]);
    }
    async function acceptSlash() {
      const c = slashItems[slashIdx];
      const typed = input.value.trim().toLowerCase();
      hideSlash();
      if (!c) return;
      // One found by its meaning is shown before it runs.
      const guess = typed !== "/" && !c.name.startsWith(typed) && (c.words || []).includes(typed.slice(1));
      if (c.args || guess) {
        input.value = c.name + " ";
        input.focus();
        resize();
        return;
      }
      input.value = "";
      resize();
      await post("/api/command", { text: c.name });
    }
    slashEl.addEventListener("click", async (ev) => {
      const row = ev.target.closest("[data-i]");
      if (!row) return;
      slashIdx = Number(row.dataset.i);
      await acceptSlash();
    });

    async function steer() {
      paste.done();
      const draft = input.value.trim();
      if (!draft) return;
      input.value = "";
      saveDraft();
      resize();
      if (!(await post("/api/steer", { text: paste.expand(draft) }))) {
        // The turn may have ended under the key: nothing is lost.
        input.value = input.value ? draft + "\n\n" + input.value : draft;
        saveDraft();
        resize();
        input.focus();
      }
    }
    // A phone or tablet with no keyboard has one Enter and no Shift+Enter:
    // there it breaks the line, and the Send button sends.
    const touch = matchMedia("(pointer: coarse) and (hover: none)");
    // With a draft in the composer, Esc stops the turn only the second time.
    const steerHint = document.getElementById("steer-hint");
    const usualHint = steerHint.innerHTML;
    let escTimer = 0;
    function disarmEsc() {
      if (!escTimer) return;
      clearTimeout(escTimer);
      escTimer = 0;
      steerHint.innerHTML = usualHint;
    }
    input.addEventListener("input", disarmEsc);
    async function escape(ev) {
      ev.preventDefault();
      if (S.running && (input.value.trim() || chips.length)) {
        if (ev.repeat) return;
        if (!escTimer) {
          steerHint.textContent = "Press Esc again to stop the turn · your draft is kept";
          escTimer = setTimeout(disarmEsc, 2000);
          return;
        }
      }
      disarmEsc();
      await post("/api/cancel", {});
    }
    input.addEventListener("keydown", async (ev) => {
      // Enter, the arrows and Esc belong to the input method while it is
      // composing (229 is how Safari says so for the Enter that commits).
      if (ev.isComposing || ev.keyCode === 229) return;
      if (!ac.hidden) {
        if (ev.key === "ArrowDown") { ev.preventDefault(); acIdx = Math.min(acIdx + 1, acItems.length - 1); acDraw(); return; }
        if (ev.key === "ArrowUp") { ev.preventDefault(); acIdx = Math.max(acIdx - 1, 0); acDraw(); return; }
        if (ev.key === "Enter" || ev.key === "Tab") { ev.preventDefault(); acAccept(); return; }
        if (ev.key === "Escape") { ev.preventDefault(); acHide(); return; }
      }
      if (!slashEl.hidden) {
        if (ev.key === "ArrowDown") { ev.preventDefault(); slashIdx = Math.min(slashIdx + 1, slashItems.length - 1); drawSlash(); return; }
        if (ev.key === "ArrowUp") { ev.preventDefault(); slashIdx = Math.max(slashIdx - 1, 0); drawSlash(); return; }
        if (ev.key === "Enter" && !ev.shiftKey) { ev.preventDefault(); await acceptSlash(); return; }
        if (ev.key === "Escape") { ev.preventDefault(); hideSlash(); return; }
      }
      if (ev.key === "Enter" && !ev.shiftKey && (ev.ctrlKey || ev.metaKey) && S.running) {
        ev.preventDefault();
        await steer();
        return;
      }
      if (ev.key === "Backspace" && input.value === "" && chips.length) {
        chips.pop();
        paintChips();
        return;
      }
      if (ev.key === "Enter" && !ev.shiftKey) {
        if (touch.matches && !ev.ctrlKey && !ev.metaKey) return;
        ev.preventDefault();
        form.requestSubmit();
      }
      const up = ev.key === "ArrowUp";
      if ((up || ev.key === "ArrowDown") && !ev.shiftKey && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        // Changed by anything but recall (a quote, an attachment) ends it.
        if (hist.idx !== -1 && input.value !== hist.shown) hist.idx = -1;
        if (!(up ? hist.items.length : hist.idx !== -1) || !atEdge(up)) return;
        ev.preventDefault();
        if (up) {
          if (hist.idx === -1) {
            hist.draft = input.value;
            hist.idx = hist.items.length - 1;
          } else if (hist.idx > 0) {
            hist.idx--;
          }
        } else if (++hist.idx >= hist.items.length) {
          hist.idx = -1;
        }
        input.value = hist.shown = hist.idx === -1 ? hist.draft : recalled(hist.items[hist.idx]);
        saveDraft();
        resize();
        return;
      }
      if (ev.key === "Escape") await escape(ev);
      if (ev.key === "s" && ev.ctrlKey && S.running) {
        ev.preventDefault();
        await steer();
      }
    });
    return { resize, saveDraft, restoreDraft, mentionOf, slashEl, hideSlash };
  };
})(window);
