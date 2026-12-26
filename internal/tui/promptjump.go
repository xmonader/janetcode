package tui

import tea "github.com/charmbracelet/bubbletea"

// Jumping between prompts in the transcript: a long session is read one
// request at a time, and paging to find where each began is slow. The line
// each entry starts on is what the last render recorded (entry.lineFrom).

// keyPromptPrev puts the nearest prompt above the top of the view there.
func (m *model) keyPromptPrev(tea.KeyMsg) (tea.Cmd, bool) {
	es := m.transcript.entries
	for i := len(es) - 1; i >= 0; i-- {
		if e := es[i]; e.kind == entryUser && e.lineFrom >= 0 && e.lineFrom < m.viewport.YOffset {
			m.viewport.SetYOffset(e.lineFrom)
			return m.syncPinned(), true
		}
	}
	m.notice.flash("no earlier prompt above")
	m.refresh(false)
	return nil, true
}

// keyPromptNext goes down to the next prompt, and past the last one back
// to the newest output, which the view then follows again.
func (m *model) keyPromptNext(tea.KeyMsg) (tea.Cmd, bool) {
	// A prompt in the last screenful cannot be put at the top: going to
	// the bottom shows it, and the key must not stick there.
	bottom := m.viewport.maxYOffset()
	for _, e := range m.transcript.entries {
		if e.kind == entryUser && min(e.lineFrom, bottom) > m.viewport.YOffset {
			m.viewport.SetYOffset(e.lineFrom)
			return m.syncPinned(), true
		}
	}
	m.viewport.GotoBottom()
	return m.syncPinned(), true
}
