package webui

import (
	"time"

	"github.com/xmonader/janetcode/internal/agent"
)

// cmdPause is /pause and the Pause button: hold the running turn before its
// next model call, or let it go on (agent/pause.go). The status line says
// which; runCommand sends it.
func (s *server) cmdPause(string) (bool, error) {
	if _, ok := s.opts.Agent.TogglePause(); !ok {
		s.notice("no turn is running to pause")
	}
	return false, nil
}

// pausedTotal is the agent's time spent paused (agent.PausedTotal).
func (s *server) pausedTotal() time.Duration {
	if s.opts.Agent == nil {
		return 0
	}
	return s.opts.Agent.PausedTotal()
}

// worked is how long the turn that began at started has run, pauses left out.
func (s *server) worked(started time.Time, pausedBefore time.Duration) time.Duration {
	return time.Since(started) - (s.pausedTotal() - pausedBefore)
}

// paintPause puts a running turn's pause on its status.
func (s *server) paintPause(st *statusPayload) {
	ag := s.opts.Agent
	if !st.Running || ag == nil || !ag.Pausable() {
		return
	}
	st.Pausable = true
	switch ag.PauseState() {
	case agent.PausePending:
		st.Pause = "pending"
		st.Phase = ag.PauseStatus() + " · " + st.Phase
	case agent.Paused:
		st.Pause = "paused"
		st.Phase = ag.PauseStatus()
	}
}
