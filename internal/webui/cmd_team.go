package webui

import "strings"

// team is /team. Starting one checks the project out, so it answers the
// page first and reports when it has.
func (s *server) team(arg string) {
	if verb, _, _ := strings.Cut(strings.TrimSpace(arg), " "); verb != "run" {
		s.showResult(s.opts.Agent.TeamCommand(s.life, arg), nil)
		return
	}
	origin, ctx := s.sess(), s.taskContext()
	go func() {
		res := s.opts.Agent.TeamCommand(ctx, arg)
		// The page may have moved to another session meanwhile.
		s.switchMu.RLock()
		defer s.switchMu.RUnlock()
		if s.sess() == origin {
			s.showResult(res, nil)
		}
	}()
}
