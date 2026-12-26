package tui

import (
	"time"

	"github.com/xmonader/janetcode/internal/agent"
)

// togglePause is /pause: hold the running turn before its next model call,
// or let it go on (agent/pause.go). While there is a pause the status line
// shows it; a note would only say it twice.
func (m *model) togglePause() {
	if _, ok := m.opts.Agent.TogglePause(); !ok {
		m.note("no turn is running to pause")
		return
	}
	m.status = ""
	m.refresh(false)
}

// elapsed is how long the running turn has been at work, pauses left out.
func (m *model) elapsed() time.Duration {
	d := time.Since(m.turn.startedAt)
	if ag := m.opts.Agent; ag != nil {
		d -= ag.PausedTotal() - m.turn.pausedBefore
	}
	return d
}

// paused reports whether the running turn is being held.
func (m *model) paused() bool {
	return m.turn.running && m.opts.Agent != nil && m.opts.Agent.PauseState() == agent.Paused
}
