package tui

import "github.com/xmonader/janetcode/internal/cron"

// fireIsolated starts one firing of a "/loop --isolated" job.
func (m *model) fireIsolated(id, prompt string) {
	ag := m.opts.Agent
	sched := ag.Cron
	if !sched.Begin(id) {
		sched.Note(id, cron.KindSkipped, "the firing before is still running")
		m.note("loop " + id + " skipped · its last firing is still running")
		m.refresh(false)
		return
	}
	m.note("loop " + id + " · running in a subagent · /agents watches it")
	m.refresh(false)
	send, life := m.send, m.life
	go func() {
		report, err := ag.RunIsolatedLoop(life, id, prompt)
		sched.End(id)
		send(loopReportMsg{id: id, report: report, err: err})
	}()
}

func (m *model) finishIsolated(msg loopReportMsg) {
	sched := m.opts.Agent.Cron
	if msg.err != nil {
		sched.Note(msg.id, cron.KindDone, "failed: "+msg.err.Error())
		m.transcript.errorf("loop %s: %s", msg.id, sanitize(msg.err.Error()))
	} else {
		sched.Note(msg.id, cron.KindDone, "isolated")
		m.transcript.info("loop " + msg.id + " · " + sanitize(msg.report))
	}
	m.refresh(false)
}
