package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/keymap"
)

// The keys that matter now, on the row above the input while it has nothing
// else to say: it was blank, so naming them costs the transcript nothing.

// keyRowShown reports whether that row is free for the keys. A short window
// has no attention to spare for them, and under a status line of the user's
// own the box's surroundings are theirs.
func (m *model) keyRowShown() bool {
	mode := m.mode()
	return !m.opts.Plain && !m.compactMode() && len(m.sline.lines) == 0 &&
		(mode == modePrompt || mode.modal()) && m.pending == nil && m.side == nil &&
		len(m.turn.queued) == 0 && len(m.turn.steering) == 0 && !m.notice.live() &&
		len(m.completions()) == 0
}

type keyHint struct{ key, does string }

// keyHints are the keys for what is going on, the most useful first: a
// narrow window drops them from the end. A key that was unbound is left
// out, and a moved one is named as it now is.
func (m *model) keyHints() []keyHint {
	var out []keyHint
	add := func(key, does string) {
		if key != "" {
			out = append(out, keyHint{i18n.KeyLabel(key), i18n.T(does)})
		}
	}
	bound := func(a keymap.Action, does string) { add(m.keys.First(a), does) }
	switch {
	case m.turn.running:
		bound(keymap.Cancel, "stops")
		bound(keymap.Submit, "queues")
		bound(keymap.Steer, "steers into this turn")
		if m.opts.Running != nil && len(m.opts.Running.List()) > 0 {
			bound(keymap.Background, "backgrounds")
		}
		bound(keymap.Expand, "expands")
	case m.input.Value() != "":
		bound(keymap.Submit, "sends")
		bound(keymap.Newline, "new line")
		bound(keymap.Cancel, "clears")
	case m.opts.Agent.Settings().Provider == nil:
		add("/connect", "picks a provider")
		add("/", "commands")
		bound(keymap.Quit, "quits")
	default:
		bound(keymap.Submit, "sends")
		add("/", "commands")
		bound(keymap.Palette, "all actions")
		add("@", "file")
		bound(keymap.ModeCycle, "mode")
	}
	return out
}

// keyRow draws the hints in width columns.
func (m *model) keyRow(width int) string {
	var row string
	for _, h := range m.keyHints() {
		part := lipgloss.NewStyle().Foreground(m.styles.col.dim).Bold(true).Render(h.key) + " " + m.styles.faint.Render(h.does)
		next := part
		if row != "" {
			next = row + m.styles.faint.Render(" · ") + part
		}
		if lipgloss.Width(next) > width {
			break
		}
		row = next
	}
	if strings.TrimSpace(row) == "" {
		return ""
	}
	return "  " + row
}
