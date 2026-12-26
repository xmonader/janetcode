// Approval card, model questions and the secret card: the three prompts
// that stop a turn and wait for the person. S.pending (the permission
// request on screen, or null) is shared: the queue counter in the transcript
// reads it. The y/a/r/n/c keys answer only while the focus is on the card,
// never from a text field. The ?approve=1 link
// (a notification's deep link) is consumed here. app.js passes the helpers
// it shares and uses the returned showAsk/showQuestions/showSecret (event
// stream and boot), paintAskQueue.
(function (global) {
  "use strict";
  global.JanetApprovals = function ({ S, esc, post, diffHTML, toolKind, markUnseen, announce, notifyAsk, input, statusEl }) {
    const ask = document.getElementById("ask");
    const askLine = document.getElementById("ask-line");
    const askRule = document.getElementById("ask-rule");
    const askRungs = document.getElementById("ask-rungs");
    const askRung = document.getElementById("ask-rung");
    const askImpact = document.getElementById("ask-impact");
    const askPreview = document.getElementById("ask-preview");
    const askWhy = document.getElementById("ask-why");
    const askWhyText = document.getElementById("ask-why-text");
    const askWhyOpen = document.getElementById("ask-why-open");
    function showWhy(open) {
      askWhy.hidden = !open;
      askWhyOpen.setAttribute("aria-expanded", String(open));
      if (!open) askWhyText.value = "";
    }
    const questionsEl = document.getElementById("questions");
    const qPrompt = document.getElementById("q-prompt");
    const qDetail = document.getElementById("q-detail");
    const qWait = document.getElementById("q-wait");
    const qOpts = document.getElementById("q-opts");
    const qOther = document.getElementById("q-other");
    const qOtherText = document.getElementById("q-other-text");
    let qWaitTimer = null;
    let pendingQs = [];
    let pendingQId = ""; // the server's id for pendingQs, sent back with the answers
    let qIdx = 0;
    let qAnswers = [];

    // askQuestion words the card as a question about the action rather
    // than the tool's internal name: "Edit mathx.go?", "Run go test ./...?"
    // instead of "Allow edit_file — mathx.go?". The target is set in code
    // so a command's own punctuation does not run into the question mark.
    const askVerbs = { edit_file: "Edit", write_file: "Write", bash: "Run", fetch_url: "Fetch", web_search: "Search the web for" };
    function askQuestion(p) {
      askLine.textContent = "";
      const verb = askVerbs[p.name];
      askLine.append(verb && p.summary ? verb + " " : "Allow " + p.name + (p.summary ? " — " : ""));
      if (p.summary) {
        const code = document.createElement("code");
        code.textContent = p.summary;
        askLine.append(code);
      }
      askLine.append("?");
      // Warnings carries each cause on its own (a path outside the workspace,
      // a hook that asked); warning is the same line joined, for old servers.
      const warns = p.warnings && p.warnings.length ? p.warnings : p.warning ? [p.warning] : [];
      if (warns.length) {
        // Each cause on its own line, under the question, not run into it.
        for (const t of warns) {
          const w = document.createElement("span");
          w.className = "ask-warn";
          w.textContent = t;
          askLine.append(w);
        }
      }
      if (p.explain) {
        // One dim line: which layer asked and how to stop it asking.
        const why = document.createElement("span");
        why.className = "ask-source";
        why.textContent = " " + p.explain;
        askLine.append(why);
      } else if (p.source) {
        const src = document.createElement("span");
        src.className = "ask-source";
        src.dataset.source = p.source;
        src.textContent = " asked by " + ({ hook: "a hook", rule: "an ask rule", egress: "the egress policy", taint: "the taint check", protected: "a protected path", tool: "the tool's guard" }[p.source] || p.source);
        askLine.append(src);
      }
    }

    // The card says where the request comes from and how many more calls are
    // lined up behind it: tool entries that have not started yet.
    const askSrc = document.getElementById("ask-src");
    const askQueue = document.getElementById("ask-queue");
    function paintAskQueue() {
      if (!S.pending) { askQueue.hidden = true; return; }
      let more = 0;
      S.latest.forEach((e) => { if (e.kind === "tool" && !e.done && !e.running && !e.denied && !e.error) more++; });
      more = Math.max(0, more - 1);
      askQueue.hidden = more === 0;
      askQueue.textContent = more + " more waiting";
    }
    // A notification's link (?approve=1) opens on the prompt that is
    // waiting: the card scrolls into view and takes focus even when a draft
    // is half-typed, since the phone was picked up to answer it. The prompt
    // may come up a moment after the page does (the hook fires just before
    // the card), so the request stays armed for a while. The parameter is
    // taken out of the address bar so a reload does not repeat it.
    // A card can arrive while the user is typing, and what they type must
    // not answer it: it does not take the focus within TYPING_MS of a
    // keystroke in a text field, and once it has it, ignores keys for
    // QUIET_MS, longer while they keep coming.
    const TYPING_MS = 1000;
    const QUIET_MS = 500;
    let typedAt = -Infinity;
    let quietUntil = 0;
    const isField = (el) => !!el && (el.tagName === "TEXTAREA" || el.tagName === "INPUT" || el.isContentEditable);
    // Any key counts in the composer; in another field, only one that edits
    // it. Tab, Esc and shortcuts such as Ctrl+K are not typing.
    const edits = (ev) => ev.type === "input" || (!ev.ctrlKey && !ev.metaKey && ev.key !== "Tab" && ev.key !== "Escape" &&
      (ev.target === input || ev.key.length === 1 || ["Backspace", "Delete", "Enter"].includes(ev.key)));
    const noteTyped = (ev) => { if (ev.isTrusted && isField(ev.target) && edits(ev)) typedAt = performance.now(); };
    document.addEventListener("keydown", noteTyped, true);
    document.addEventListener("input", noteTyped, true);
    const mayTakeFocus = () => performance.now() - typedAt >= TYPING_MS &&
      !(document.activeElement === input && input.value.trim() !== "") &&
      !document.activeElement?.closest("#paste-edit");
    const settle = () => { quietUntil = performance.now() + QUIET_MS; };
    // quiet swallows a key that landed on a card which has only just taken
    // the focus.
    function quiet(ev) {
      if (performance.now() >= quietUntil) return false;
      if (ev.key.length !== 1 && ev.key !== "Enter") return false;
      ev.preventDefault();
      ev.stopPropagation();
      settle();
      return true;
    }
    let wantApprove = false;
    function focusApproval() {
      if (!wantApprove || !S.pending) return false;
      wantApprove = false;
      ask.scrollIntoView({ block: "center" });
      ask.focus();
      settle();
      return true;
    }
    try {
      const qs = new URLSearchParams(location.search);
      if (qs.get("approve")) {
        wantApprove = true;
        qs.delete("approve");
        const rest = qs.toString();
        history.replaceState(null, "", location.pathname + (rest ? "?" + rest : "") + location.hash);
        setTimeout(() => {
          if (!wantApprove) return;
          wantApprove = false;
          statusEl.textContent = "Nothing is waiting for approval now: it may already have been answered.";
        }, 20000);
      }
    } catch (_) {}

    function showAsk(p) {
      const was = ask.hidden ? null : S.pending;
      S.pending = p && p.name ? p : null;
      // Answered from the card: the keyboard goes back to the composer, but
      // a phone is not made to bring its own up.
      const answered = !S.pending && ask.contains(document.activeElement);
      ask.hidden = !S.pending;
      if (!S.pending) {
        if (answered && !matchMedia("(pointer: coarse)").matches) input.focus();
        return;
      }
      markUnseen();
      askQuestion(p);
      askSrc.textContent = toolKind(p.name || "").k + " · " + (p.name || "tool");
      paintAskQueue();
      // A new request, not the same one sent again on a reconnect.
      const same = was && was.name === p.name && was.summary === p.summary && was.preview === p.preview;
      if (!same) {
        // A reason half typed for one call is not sent with another.
        showWhy(false);
        announce("Approval needed. " + askLine.textContent + (p.impact ? " " + p.impact : ""));
        notifyAsk(askLine.textContent);
        // Focus goes to the card, not to Allow: a stray Enter must not
        // approve a command. It stays put while the user is typing.
        if (!focusApproval() && mayTakeFocus()) ask.focus();
        if (ask.contains(document.activeElement)) settle();
      } else {
        focusApproval();
      }
      showRungs(p);
      // The rung picker already names the rule; a "rule:" line above it
      // said the same thing twice.
      askRule.hidden = !p.rule || !askRungs.hidden;
      if (!askRule.hidden) askRule.textContent = "rule: " + p.rule + (p.learned ? "  ·  " + p.learned : "");
      askImpact.hidden = !p.impact;
      if (p.impact) askImpact.textContent = p.impact;
      askPreview.hidden = !p.preview;
      if (p.preview) askPreview.innerHTML = diffHTML(p.preview);
    }

    // The ladder of rules "Remember this rule" may save, narrowest first
    // (see perm.SuggestLadder). One rung is no choice at all, so the card
    // stays as it was and the line above already names the rule.
    function showRungs(p) {
      const rungs = Array.isArray(p.rungs) ? p.rungs : [];
      askRungs.hidden = rungs.length < 2;
      askRung.innerHTML = "";
      if (askRungs.hidden) return;
      rungs.forEach((r, i) => {
        const o = document.createElement("option");
        o.value = r.rule;
        o.textContent = r.rule + (r.learned ? "  ·  " + r.learned : "");
        o.selected = i === (p.ruleIndex || 0);
        askRung.appendChild(o);
      });
    }

    // chosenRule is the rung the card has selected, "" when it offers no
    // choice — the server then saves the one it proposed.
    function chosenRule() {
      return askRungs.hidden ? "" : askRung.value;
    }

    function showQuestions(qs, id) {
      pendingQs = Array.isArray(qs) && qs.length ? qs : [];
      pendingQId = pendingQs.length ? id || "" : "";
      qIdx = 0;
      qAnswers = [];
      questionsEl.hidden = pendingQs.length === 0;
      if (!pendingQs.length) {
        qOpts.innerHTML = "";
        qOther.hidden = true;
        showWait(null);
        return;
      }
      renderQuestion();
      // Not taken to the card, so a screen reader is told where it is.
      if (!questionsEl.contains(document.activeElement)) announce("Question. " + qPrompt.textContent);
    }

    function renderQuestion() {
      const q = pendingQs[qIdx];
      if (!q) return;
      qPrompt.textContent = q.prompt || "Choose";
      qDetail.hidden = !q.detail;
      qDetail.textContent = q.detail || "";
      const opts = (q.options || []).concat([{ label: "Other", description: "type your own answer" }]);
      // The model's recommendation is marked and focused, so Enter takes
      // it: it is what the turn goes on with if nobody answers in time.
      qOpts.innerHTML = opts.map((o) => {
        const rec = q.recommended && o.label === q.recommended;
        return `<button type="button" data-label="${esc(o.label)}"${rec ? ' class="recommended"' : ""}>${esc(o.label)}${rec ? " (recommended)" : ""}</button>`;
      }).join("") + (q.proceeded ? `<button type="button" data-dismiss="1" class="secondary">Dismiss</button>` : "");
      qOther.hidden = true;
      qOtherText.value = "";
      showWait(q);
      const rec = qOpts.querySelector("button.recommended");
      // Enter and Space press the focused answer, so it waits like the
      // approval card does.
      if (rec && mayTakeFocus()) { rec.focus(); settle(); }
    }

    // showWait says how long the question still holds the turn ("no answer
    // in 1m12s and it proceeds with 9000"), or that the turn went on and an
    // answer now reaches the model as a late one. Nothing for a question
    // that waits as long as it takes.
    function showWait(q) {
      if (qWaitTimer) { clearInterval(qWaitTimer); qWaitTimer = null; }
      const line = () => {
        if (!q || !q.recommended) return "";
        if (q.proceeded) return "Went on with " + q.recommended + " (recommended). Answer now and the model gets it as a late answer.";
        if (!q.deadline) return "";
        const left = Math.max(0, Math.round((Date.parse(q.deadline) - Date.now()) / 1000));
        const t = left >= 60 ? Math.floor(left / 60) + "m" + String(left % 60).padStart(2, "0") + "s" : left + "s";
        return "No answer in " + t + " and it proceeds with " + q.recommended + " (recommended).";
      };
      const text = line();
      qWait.hidden = !text;
      qWait.textContent = text;
      if (text && q && !q.proceeded && q.deadline) {
        qWaitTimer = setInterval(() => { qWait.textContent = line(); }, 1000);
      }
    }

    qOpts.addEventListener("click", async (ev) => {
      if (ev.target.closest("button[data-dismiss]")) {
        await sendAnswers(pendingQs.map(() => ({ label: "skipped" })));
        return;
      }
      const b = ev.target.closest("button[data-label]");
      if (!b) return;
      if (b.dataset.label === "Other") {
        qOther.hidden = false;
        qOtherText.focus();
        return;
      }
      await pickAnswer(b.dataset.label, "");
    });
    qOther.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      await pickAnswer("Other", qOtherText.value.trim());
    });

    async function pickAnswer(label, reason) {
      qAnswers.push({ label, reason });
      qIdx++;
      if (qIdx < pendingQs.length) {
        renderQuestion();
        return;
      }
      await sendAnswers(qAnswers);
    }

    // sendAnswers answers the questions on the card by their id. The next
    // batch can arrive on the event stream before this request returns, so
    // the card is taken down only while it still shows the one answered.
    async function sendAnswers(answers) {
      const id = pendingQId;
      await post("/api/question", { id, answers });
      if (pendingQId === id) showQuestions([]);
    }

    const secretCard = document.getElementById("secret-card");
    const secretInput = document.getElementById("secret-input");
    // showSecret draws the private card for a request_secret call. The page
    // is only ever told the model's words; the value lives in this password
    // field until it is posted and is blanked straight after.
    let secretId = "";
    function showSecret(s) {
      secretInput.value = "";
      secretId = s ? s.id || "" : "";
      secretCard.hidden = !s;
      if (!s) return;
      document.getElementById("secret-title").textContent = "Secret requested: " + (s.name || "");
      document.getElementById("secret-why").textContent = "Why: " + (s.purpose || "");
      document.getElementById("secret-use").textContent = "Use: " + (s.usage || "");
      document.getElementById("secret-env").textContent = "Available to commands as $" + (s.env_var || "") + " for this session only.";
      announce("Secret requested: " + (s.name || ""));
      // What is being typed for the composer must not become the secret,
      // nor its Enter send it.
      if (mayTakeFocus()) { secretInput.focus(); settle(); }
    }
    async function answerSecret(declined) {
      const value = declined ? "" : secretInput.value;
      secretInput.value = "";
      if (!declined && !value) return;
      const id = secretId;
      const ok = await post("/api/secret", { id, value, declined });
      // The next request may be on the card already (see sendAnswers).
      if (ok && secretId === id) showSecret(null);
    }
    secretCard.addEventListener("submit", (ev) => { ev.preventDefault(); answerSecret(false); });
    document.getElementById("secret-decline").addEventListener("click", () => answerSecret(true));

    ask.addEventListener("click", async (ev) => {
      if (ev.target.closest("#ask-why-open")) { openWhy(); return; }
      const b = ev.target.closest("button[data-d]");
      if (!b) return;
      await decide(b.dataset.d);
    });
    function decide(decision) {
      // Deny takes along whatever reason has been typed.
      const reason = decision === "deny" ? askWhyText.value.trim() : "";
      return post("/api/permission", { decision, reason, rule: chosenRule(), id: S.pending && S.pending.id });
    }
    function openWhy() {
      const was = askWhy.hidden;
      showWhy(true);
      if (was) askWhy.scrollIntoView({ block: "nearest" });
      askWhyText.focus();
    }
    askWhy.addEventListener("submit", (ev) => { ev.preventDefault(); decide("deny"); });
    askWhyText.addEventListener("keydown", (ev) => {
      if (ev.key !== "Escape" || ev.isComposing || ev.keyCode === 229) return;
      ev.preventDefault();
      ev.stopPropagation();
      showWhy(false);
      ask.focus();
    });
    const keys = { y: "allow", a: "session", r: "always", n: "deny", c: "cancel" };
    ask.addEventListener("keydown", async (ev) => {
      if (ev.ctrlKey || ev.metaKey || ev.altKey || ev.isComposing || ev.keyCode === 229) return;
      if (ev.target.closest("input, select, textarea") || quiet(ev)) return;
      const k = ev.key.toLowerCase();
      const d = keys[k];
      if ((!d && k !== "w") || ev.repeat) return;
      // The card has the key: n must not also step to the next prompt.
      ev.preventDefault();
      ev.stopPropagation();
      if (d) await decide(d);
      else openWhy();
    });
    for (const card of [questionsEl, secretCard, askWhy]) {
      if (card !== askWhy) card.addEventListener("keydown", quiet, true);
      // The Enter that commits composed text must not send the form.
      card.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" && (ev.isComposing || ev.keyCode === 229)) ev.preventDefault();
      });
    }
    return { showAsk, showQuestions, showSecret, paintAskQueue };
  };
})(window);
