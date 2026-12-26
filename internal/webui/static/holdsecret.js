// The card for a message that holds a credential. The server refused it
// (428) and kept nothing; ask() resolves with the user's choice, which
// post() in app.js sends the message again with, or "" to go back to
// editing. The card names the kind found and never shows the value.
(function (global) {
  "use strict";
  global.JanetHold = function () {
    const card = document.getElementById("hold-card");
    let settle = null;
    function close(choice) {
      if (!settle) return;
      const done = settle;
      settle = null;
      card.hidden = true;
      done(choice);
    }
    card.addEventListener("click", (ev) => {
      const b = ev.target.closest("button[data-choice]");
      if (b) close(b.dataset.choice);
    });
    // Capture: esc here goes back to the composer, it does not stop a turn.
    document.addEventListener("keydown", (ev) => {
      if (!settle || ev.key !== "Escape") return;
      ev.preventDefault();
      ev.stopImmediatePropagation();
      close("");
    }, true);
    function ask(held) {
      // One question at a time: a second message goes back to the composer.
      if (settle) return Promise.resolve("");
      document.getElementById("hold-kinds").textContent = held.held || "";
      document.getElementById("hold-help").textContent = held.shell
        ? "The command runs as typed. The choice is about what the model is given of it."
        : "Keep it private saves it for this session: the message names a variable and commands can use it.";
      card.hidden = false;
      // The focused choice is the one that sends the least.
      card.querySelector("button[data-choice]").focus();
      return new Promise((resolve) => { settle = resolve; });
    }
    return { ask };
  };
})(window);
