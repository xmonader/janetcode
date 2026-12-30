package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/perm"
)

// A permission prompt lists its choices one per line in the input box,
// each in words and with its key. Up and down move, enter takes the
// highlighted one, and the letters and clicks answer as ever.

type choice struct{ key, label, note string }

// choices are what the pending prompt offers, in the words of what the
// agent does with each answer (see agent.applyDecision).
func (m *model) choices() []choice {
	c := m.pending.call
	once := i18n.T("Allow this once")
	if c.KeepsHost {
		once = i18n.T("Allow, and this host until I quit")
	}
	out := []choice{{key: "y", label: once}}
	if !c.OnceOnly {
		session := i18n.Tf("Allow %s until I quit", sanitize(c.Name))
		if c.Subagent {
			session = i18n.Tf("Allow %s for this subagent", sanitize(c.Name))
		}
		out = append(out, choice{key: "a", label: session})
	}
	rule, learned := c.Rule, c.Learned
	if r := rungAt(c, m.rung); r.Rule != "" {
		rule, learned = r.Rule, r.Learned
	}
	if rule != "" && !c.OnceOnly && !c.NoSave {
		r := choice{key: "r", label: m.ruleLabel(sanitize(rule), c.Subagent)}
		if learned != "" {
			r.note = learnedHeadline(learned)
		}
		out = append(out, r)
	}
	if m.canEditProposal() {
		out = append(out, choice{key: "e", label: i18n.T("Edit it first")})
	}
	return append(out, choice{key: "n", label: i18n.T("No, and say why")}, choice{key: "c", label: i18n.T("Stop here")})
}

// ruleLabel words the rule r would allow: a command's pattern alone,
// which is what people read, and any other rule whole.
func (m *model) ruleLabel(rule string, subagent bool) string {
	what := shortenPaths(m.opts.Cwd, m.suggestedRule(rule))
	if r, err := perm.Parse(rule); err == nil {
		switch {
		case r.Pattern == "":
			what = i18n.Tf("every %s", r.Tool)
		case r.Tool == "bash" && !strings.Contains(r.Pattern, ":"):
			what = r.Pattern
		}
	}
	if subagent {
		return i18n.Tf("Allow %s, this subagent only", what)
	}
	return i18n.Tf("Always allow %s", what)
}

// choiceRow is the highlighted choice.
func (m *model) choiceRow(n int) int { return min(max(m.pending.row, 0), n-1) }

func (m *model) moveChoice(d int) {
	n := len(m.choices())
	m.pending.row = (m.choiceRow(n) + d + n) % n
	m.pending.picked = true
	m.refresh(false)
}

// takeChoice is enter at a prompt. Enter is also what sends a message, so
// it answers only when it cannot have been meant for one: not as the
// prompt appears or just after typing, and not while a message waits
// unless the arrows have shown the user is choosing.
func (m *model) takeChoice() (tea.Cmd, bool) {
	p := m.pending
	switch {
	case time.Since(p.shownAt) < clickGuard || time.Since(p.heldAt) < clickGuard || time.Since(m.lastTyped) < typingPause:
		p.heldAt = time.Now()
		m.status = i18n.T("the question has just appeared · press enter again to answer it")
	case p.draft != "" && !p.picked:
		m.status = i18n.T("your message is kept · press y, or choose with ↑↓ then enter")
	default:
		c := m.choices()
		key := c[m.choiceRow(len(c))].key
		if key == "y" {
			m.answer(agent.Allow, "")
			return nil, true
		}
		return m.handlePendingKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	}
	m.refresh(false)
	return nil, true
}

// choiceTranscript is the fewest transcript rows the list leaves; a
// window that cannot spare them gets the compact form.
const choiceTranscript = 3

// choiceLines are the input box's rows while a prompt is up, nil without
// one. A short window gets the highlighted choice over the key line, so
// that enter still takes only what is on screen.
func (m *model) choiceLines() []string {
	if m.pending == nil || m.denying || m.input.Value() != "" {
		return nil
	}
	choices := m.choices()
	idx := m.choiceRow(len(choices))
	// Columns after the two of the marker, as permissionKeys counts them.
	room := m.width - 8 - m.gutter()
	// What else claims rows: header, status, notice, borders.
	other := 5 + len(m.permissionWhyRows()) + len(m.sline.lines)
	if m.pending.call.Impact != "" {
		other++
	}
	spare := m.height - other - choiceTranscript
	if spare < len(choices) {
		at := fmt.Sprintf("↑↓ %d/%d · enter", idx+1, len(choices))
		row := m.choiceLine(choices, idx, idx, room-lipgloss.Width(at)-3)
		return []string{fitLine(row+"   "+m.styles.faint.Render(at), room+2), "  " + keyLine(m.styles, m.pendingKeys())}
	}
	lines := make([]string, len(choices))
	for i := range choices {
		lines[i] = m.choiceLine(choices, i, idx, room)
		if i == idx {
			lines[i] = on(m.styles.surf.chosen, lines[i], m.width-4-m.gutter())
		}
	}
	if spare > len(choices) {
		lines = append(lines, "  "+m.styles.faint.Render(fitLine(m.choiceHint(), room)))
	}
	return lines
}

// choiceHint is the line under the list.
func (m *model) choiceHint() string {
	hint := i18n.T("↑↓ move · enter picks · esc says no")
	if m.pending.draft != "" {
		hint = i18n.T("your message is kept · press y, or choose with ↑↓ then enter")
	}
	if k := m.keys.First(keymap.Expand); k != "" && m.pendingClipped(m.pending.call) {
		hint += " · (" + k + " expands)"
	}
	return hint
}

// choiceLine draws choice i in room columns: the label, its key in one
// column down the list, then for r the way to widen the rule. The mark
// makes the label and key clickable (see zones.go).
func (m *model) choiceLine(choices []choice, i, idx, room int) string {
	c := choices[i]
	rungs := len(m.pending.call.Rungs)
	col := 0
	for _, o := range choices {
		col = max(col, lipgloss.Width(o.label))
	}
	// The key, and beside r the ladder's place, are never pushed off.
	reserve := 3
	ladder := ""
	if rungs > 1 {
		ladder = fmt.Sprintf("←→ %d/%d", m.rung+1, rungs)
		reserve += lipgloss.Width(ladder) + 3
	}
	col = min(max(col, 36), max(room-reserve, 8))
	label := pad(c.label, col)
	mark := "  "
	if i == idx {
		mark, label = m.styles.accent.Render("▸ "), m.styles.key.Bold(true).Render(label)
	}
	line := zoneMark("perm:"+c.key) + mark + label + "  " + m.styles.warn.Bold(true).Render(c.key) + zoneMark("")
	if c.key != "r" {
		return line
	}
	left := room - col - 3
	extra := ""
	if ladder != "" {
		extra = fitPhrase(left-3, "←→ "+i18n.T("wider or narrower")+fmt.Sprintf(" (%d/%d)", m.rung+1, rungs), ladder)
	}
	if c.note != "" && lipgloss.Width(extra)+lipgloss.Width(c.note)+3 <= left-3 {
		extra = strings.TrimPrefix(extra+" · "+c.note, " · ")
	}
	if extra != "" {
		line += "   " + m.styles.faint.Render(extra)
	}
	return line
}
