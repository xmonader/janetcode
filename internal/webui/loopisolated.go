package webui

import "github.com/xmonader/janetcode/internal/cron"

// fireIsolated is one firing of a "/loop --isolated" job: it runs beside
// whatever the session is doing and posts its short report.
func (s *server) fireIsolated(id, prompt string) {
	ag := s.opts.Agent
	sched := ag.Cron
	if !sched.Begin(id) {
		sched.Note(id, cron.KindSkipped, "the firing before is still running")
		s.notice("loop " + id + " skipped · its last firing is still running")
		return
	}
	s.notice("loop " + id + " · running in a subagent")
	go func() {
		defer sched.End(id)
		report, err := ag.RunIsolatedLoop(s.life, id, prompt)
		if err != nil {
			sched.Note(id, cron.KindDone, "failed: "+err.Error())
			s.errf("loop %s: %v", id, err)
			return
		}
		sched.Note(id, cron.KindDone, "isolated")
		s.sheet("loop "+id, report)
	}()
}
