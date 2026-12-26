// The files a turn made or changed that a person would take away: a card
// under the turn with each one's name, size and Download, and a preview for
// an image. The server picks the files (download.go).
(function (global) {
  "use strict";
  global.JanetDownloads = function ({ log, stick, follow }) {
    const { esc, icon } = global.JanetRender;
    const cards = new Map(); // turn -> node, kept so a preview is not refetched

    function html(t) {
      const rows = t.files.map((f) => {
        const url = JanetEditor.downloadURL(f.abs);
        // The stamp makes a changed image load again.
        const preview = f.image ? `<img src="${esc(url + "&v=" + f.stamp)}" alt="${esc("Preview of " + f.path)}" loading="lazy">` : "";
        return `<li><div class="dlr"><span class="dl-name">${esc(f.path)}</span><span class="dl-size">${esc(f.size)}</span>` +
          `<a class="dl-get" href="${esc(url)}" download aria-label="${esc("Download " + f.path)}">${icon("download")}Download</a></div>${preview}</li>`;
      }).join("");
      const more = t.more ? `<li class="dl-more">${t.more} more file${t.more === 1 ? "" : "s"}</li>` : "";
      const n = t.files.length + (t.more || 0);
      return `<header>${n} file${n === 1 ? "" : "s"} to take away</header><ul>${rows}${more}</ul>`;
    }

    // paint puts each turn's card at the end of that turn, after the
    // changed-files card.
    return function paint(turns) {
      const was = stick();
      const wanted = new Set();
      const users = [...log.querySelectorAll("article.turn.you")];
      for (const t of turns || []) {
        wanted.add(t.turn);
        let card = cards.get(t.turn);
        if (!card || !card.isConnected) {
          card = document.createElement("div");
          card.className = "turn-downloads";
          card.dataset.turnDownloads = t.turn;
          cards.set(t.turn, card);
        }
        const body = html(t);
        if (card.dataset.body !== body) { card.dataset.body = body; card.innerHTML = body; }
        const next = users[t.turn] || null;
        const placed = card.isConnected && (next ? card.nextElementSibling === next : card === log.lastElementChild);
        if (!placed) {
          if (next) log.insertBefore(card, next); else log.appendChild(card);
        }
      }
      for (const [turn, card] of cards) {
        if (!wanted.has(turn)) { card.remove(); cards.delete(turn); }
      }
      follow(was);
    };
  };
})(window);
