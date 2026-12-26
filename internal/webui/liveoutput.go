package webui

import "github.com/xmonader/janetcode/internal/agent"

// liveOutput is the last lines of a running command, for the tool card of
// the entry with this id.
type liveOutput struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// emitLive sends a running command's latest lines to the pages open now.
// Unlike emit it keeps nothing: the lines are not part of the entry, so a
// reload, /export and the guest view never see them, and the result
// replaces them. A page that is behind misses an update rather than being
// dropped for one.
func (s *server) emitLive(call *agent.ToolCall, text string) {
	if call == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.findToolLocked(call)
	if e == nil || !e.Running {
		return
	}
	msg := envelope{Type: "tool_output", Live: &liveOutput{ID: e.ID, Text: text}}
	for ch := range s.subs {
		if len(ch) < cap(ch)/2 {
			ch <- msg
		}
	}
}
