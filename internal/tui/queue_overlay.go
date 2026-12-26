// /queue: the live list of what is waiting behind the running turn, to
// edit, drop, reorder or send now. ↑ on an empty prompt still takes back
// the last one; this reaches the rest.
package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/textfmt"
)

const overlayQueue = "queue"

func (m *model) queueCommand() {
	m.openOverlay(overlayQueue)
	m.ov.sent = m.turn.sent
	m.refresh(false)
}

// syncQueue keeps the highlight on the entry it was on: the turn can end
// and send the first one while the list is open, which moves the rest up.
func (m *model) syncQueue() {
	m.ov.idx = max(m.ov.idx-(m.turn.sent-m.ov.sent), 0)
	m.ov.sent = m.turn.sent
	m.ov.clampIdx(len(m.turn.queued))
}

func (m *model) handleQueueKey(msg tea.KeyMsg) tea.Cmd {
	m.syncQueue()
	n := len(m.turn.queued)
	m.ov.note = ""
	switch k := keyName(msg); {
	case k == "esc", k == "ctrl+c":
		m.closeOverlay()
		return nil
	case m.ov.listKey(k, n):
	case n == 0:
	case k == "enter", k == "e":
		m.editQueued(m.ov.idx)
		return nil
	case k == "d", k == "delete":
		m.removeQueued(m.ov.idx)
		m.ov.clampIdx(len(m.turn.queued))
	case k == "shift+up", k == "K":
		m.moveQueued(-1)
	case k == "shift+down", k == "J":
		m.moveQueued(1)
	case k == "s", k == "ctrl+s":
		m.sendNowQueued(m.ov.idx)
	}
	m.refresh(false)
	return nil
}

func (m *model) removeQueued(i int) string {
	text := m.turn.queued[i]
	// A new slice: the old one may still back what was handed out.
	m.turn.queued = append(m.turn.queued[:i:i], m.turn.queued[i+1:]...)
	return text
}

func (m *model) moveQueued(d int) {
	i, j := m.ov.idx, m.ov.idx+d
	if j < 0 || j >= len(m.turn.queued) {
		return
	}
	m.turn.queued[i], m.turn.queued[j] = m.turn.queued[j], m.turn.queued[i]
	m.ov.idx = j
}

// editQueued moves an entry to the composer. A draft already there stays,
// under it, as when a cancel hands the queue back.
func (m *model) editQueued(i int) {
	text := m.removeQueued(i)
	if bigPaste(text) {
		text = m.storePaste(text)
	}
	if draft := strings.TrimSpace(m.input.Value()); draft != "" {
		text += "\n\n" + draft
	}
	m.closeOverlay()
	m.hist.leave()
	m.setInput(text)
	m.status = "editing a queued message · enter puts it at the end of the queue"
	m.refresh(false)
}

// sendNowQueued hands an entry to the running turn, as ctrl+s does with
// what is typed. A shell line and a file comment's request are not words to
// the model, so they wait.
func (m *model) sendNowQueued(i int) {
	text := m.turn.queued[i]
	switch {
	case !m.turn.running:
		m.ov.note = "no turn is running to steer"
	case strings.HasPrefix(text, "!"):
		m.ov.note = "a shell command runs when the turn ends; it cannot be sent into the turn"
	case m.ai.disk[text]:
		m.ov.note = "a file comment's request starts its own turn; it cannot be sent into this one"
	default:
		m.removeQueued(i)
		m.ov.clampIdx(len(m.turn.queued))
		m.steer(text)
		m.ov.note = "sent into the running turn"
	}
}

// queuedKind names an entry that is not an ordinary prompt. Settings
// commands are never here: the terminal applies them as they are typed.
func (m *model) queuedKind(text string) string {
	switch {
	case m.ai.disk[text]:
		return "file comment"
	case strings.HasPrefix(text, "!"):
		return "shell"
	}
	return ""
}

func (m *model) queueListView(height int) string {
	m.syncQueue()
	w := min(dialogWidth, m.width-4)
	fit := func(s string) string { return truncateLine(s, w-4) }
	head := []string{
		fit(m.styles.key.Render("Queue")),
		fit(m.styles.dim.Render("live · sent in this order, one turn each")),
	}
	if m.ov.note != "" {
		head = append(head, fit(m.styles.warn.Render(m.ov.note)))
	}
	head = append(head, "")
	if len(m.turn.queued) == 0 {
		head = append(head, fit(m.styles.dim.Render("nothing is queued")),
			fit(m.styles.faint.Render("what you send while a turn runs waits here")))
		return m.listBox(height, w, head, nil, []string{fit(m.styles.faint.Render("esc close"))})
	}
	items := make([][]string, len(m.turn.queued))
	for i, text := range m.turn.queued {
		mark := "  "
		if i == m.ov.idx {
			mark = m.styles.accent.Render("▸ ")
		}
		shown, _ := secret.Redact(text)
		line := mark + m.styles.key.Render(fmt.Sprintf("%d", i+1)) + "  "
		if kind := m.queuedKind(text); kind != "" {
			line += m.styles.warn.Render(kind) + "  "
		}
		items[i] = []string{fit(line + sanitize(textfmt.OneLine(shown)))}
	}
	foot := []string{"",
		fit(m.styles.faint.Render("↑↓ choose · enter edit · d delete · s send now")),
		fit(m.styles.faint.Render("shift+↑↓ (or K J) move · esc close"))}
	return m.listBox(height, w, head, items, foot)
}
