// The messages waiting behind the running turn, listed above the composer:
// edit (back into the composer), delete, reorder, or send now as steering.
// The list comes with the status event; app.js calls paint() with it. Each
// entry is named by the server's id, so a click on one that has started is
// answered with a conflict, not applied to its neighbour.
(function (global) {
  "use strict";
  global.JanetQueue = function ({ icon, input, statusEl, explain, setComposer, paste }) {
    const list = document.getElementById("queue");
    let shown = "";

    async function act(id, action) {
      // A command already in the composer would swallow the appended text.
      if (action === "edit" && /^\s*[/!]/.test(input.value)) {
        statusEl.textContent = "Send or clear the command in the composer first.";
        return;
      }
      let r;
      try {
        r = await fetch("/api/queue", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ id, action }) });
      } catch (_) {
        statusEl.textContent = "Cannot reach janetcode. Is it still running?";
        return;
      }
      if (!r.ok) { statusEl.textContent = explain(await r.text()) || r.statusText; return; }
      if (action !== "edit") return;
      let { text } = await r.json();
      // A big one comes back as a chip, as it was pasted, and so does one
      // that starts like a command: sent again it is still a prompt.
      text = paste.shrink(text, /^\s*[/!]/.test(text), "Queued text");
      // A draft stays where it is; the queued text goes under it.
      const draft = input.value.replace(/\s+$/, "");
      setComposer(draft ? draft + "\n\n" + text : text);
    }

    function button(q, action, label, content, off) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "act";
      b.dataset.id = q.id;
      b.dataset.act = action;
      b.title = label;
      b.setAttribute("aria-label", label + ": " + q.text.slice(0, 60));
      if (content.startsWith("<")) b.innerHTML = content; else b.textContent = content;
      b.disabled = !!off;
      return b;
    }

    function paint(queue) {
      queue = queue || [];
      // The status repeats twice a second; redraw only on a change, so a
      // focused button is not taken from under the keyboard.
      const now = JSON.stringify(queue);
      if (now === shown) return;
      shown = now;
      const at = list.contains(document.activeElement) ? document.activeElement.dataset : null;
      const held = at && { id: at.id, act: at.act };
      list.hidden = !queue.length;
      list.replaceChildren(...queue.map((q, i) => {
        const li = document.createElement("li");
        li.dataset.id = q.id;
        const text = document.createElement("span");
        text.className = "q-text";
        text.textContent = (q.setting ? "Setting: " : "") + q.text;
        text.title = q.text;
        li.append(text);
        if (!q.setting) li.append(button(q, "send", "Send now, steering the running turn", "Send now"));
        if (q.editable) li.append(button(q, "edit", "Edit in the composer", icon("pencil")));
        li.append(
          button(q, "up", "Move up", icon("chevron-up"), i === 0),
          button(q, "down", "Move down", icon("chevron-down"), i === queue.length - 1),
          button(q, "delete", "Delete", icon("x")));
        return li;
      }));
      if (held) list.querySelector(`[data-id="${held.id}"][data-act="${held.act}"]`)?.focus();
    }
    list.addEventListener("click", (ev) => {
      const b = ev.target.closest("button[data-act]");
      if (b) act(b.dataset.id, b.dataset.act);
    });
    return { paint };
  };
})(window);
