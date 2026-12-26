package tui

// typedByHand records a line that came from the person at the composer,
// as submitAs will receive it.
func (m *model) typedByHand(text string) {
	if m.byHand == nil {
		m.byHand = map[string]bool{}
	}
	m.byHand[text] = true
}

// tellTyped tells the agent the turn about to start is one the user typed,
// when raw is such a line. What was pasted stays a placeholder in raw, so
// pasted text is not passed on as the user's request.
func (m *model) tellTyped(raw string) {
	if m.byHand[raw] {
		delete(m.byHand, raw)
		m.opts.Agent.PersonTyped(raw)
	}
}
