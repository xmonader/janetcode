package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
)

// retryHint follows the error of a turn /retry can carry on.
const retryHint = "/retry runs the turn again from where it stopped"

// cmdRetry carries on the last turn, which failed or was cancelled (see
// agent.Retry). It runs like a turn the user started: same spinner, same
// esc, same verdict.
func (m *model) cmdRetry(text string, fields []string) (tea.Cmd, bool) {
	if m.turn.running {
		m.transcript.errorf("a turn is already running")
		return nil, false
	}
	ag := m.opts.Agent
	if err := ag.Retryable(); err != nil {
		m.transcript.info(err.Error())
		return nil, false
	}
	if ag.Settings().Provider == nil {
		m.transcript.errorf("not connected to a provider yet: run /connect")
		return nil, false
	}
	m.cancelLimit()
	m.transcript.info("retrying the last turn")
	m.startTurn("thinking")
	ctx, cancel := context.WithCancel(m.life)
	m.turn.cancel = cancel
	send, queue := m.send, m.queue
	m.repin()
	m.refresh(false)
	go func() {
		send(agentDoneMsg{err: ag.Retry(ctx, queue.push)})
	}()
	return m.spinner.Tick, true
}
