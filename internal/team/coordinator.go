package team

import (
	"context"
	"fmt"
	"strings"
)

// coordinate runs a team whose coordinator decides what happens: it runs,
// the members it assigned run, and it runs again with their reports, until
// it finishes. The scheduler, limits and lifecycle are the flow's.
func (e *Engine) coordinate(ctx context.Context) {
	boss := e.spec.Coordinator
	for !e.over() {
		extra := e.coordinatorNote()
		r := e.turnOfCoordinator(ctx, extra)
		if e.over() || !r.ok {
			return
		}
		t := r.turn
		if !t.finished && len(t.assigned) == 0 && !t.wanted {
			e.notify("%s ended without assigning or finishing; asking once more", boss)
			r = e.turnOfCoordinator(ctx, "You ended your turn without calling assign or finish. Call one of them now.")
			if e.over() || !r.ok {
				return
			}
			t = r.turn
		}
		switch {
		case t.finished:
			e.mu.Lock()
			e.report = e.opt.Clean(t.final)
			e.mu.Unlock()
			return
		case len(t.assigned) == 0:
			e.mu.Lock()
			e.report = r.report
			if t.wanted {
				e.endLocked(Stopped, fmt.Sprintf("stopped at the round limit of %d before the coordinator finished", e.spec.Rounds()))
			} else {
				e.endLocked(Finished, "finished, but "+boss+" never called finish: the report is its last words")
			}
			e.mu.Unlock()
			return
		}
		var names []string
		e.mu.Lock()
		for _, a := range t.assigned {
			m := e.member(a.to)
			if m.state == Dismissed {
				continue
			}
			m.inbox = append(m.inbox, note{from: "teammate " + boss + ", the coordinator, who assigns you this", text: e.opt.Clean(a.message)})
			names = append(names, a.to)
		}
		e.mu.Unlock()
		for _, n := range names {
			e.notify("%s assigns %s", boss, n)
		}
		got := e.stage(ctx, names, Work)
		e.mu.Lock()
		m := e.member(boss)
		for _, g := range got {
			if g.ok {
				m.inbox = append(m.inbox, note{from: "teammate " + g.name, text: g.report})
			} else if e.member(g.name).state == Dismissed {
				m.inbox = append(m.inbox, note{from: "the team", text: g.name + " was dismissed and did not report."})
			}
		}
		e.mu.Unlock()
		if e.over() {
			e.setReport(got)
			return
		}
		e.mu.Lock()
		e.rounds++
		e.mu.Unlock()
	}
}

// turnOfCoordinator runs one turn of the coordinator.
func (e *Engine) turnOfCoordinator(ctx context.Context, extra string) result {
	return e.job(ctx, e.spec.Coordinator, Coordinate, extra)
}

// coordinatorNote is what a coordinator is told as a turn starts: the team
// as it stands, and how much is left.
func (e *Engine) coordinatorNote() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var b strings.Builder
	first := e.member(e.spec.Coordinator).turns == 0
	if first {
		b.WriteString("Your team (assign work with assign; several calls in one turn work at the same time; end with finish):\n")
	} else {
		b.WriteString("Your team now:\n")
	}
	for _, sm := range e.spec.Members {
		if sm.Name == e.spec.Coordinator {
			continue
		}
		kind := "reads only"
		if sm.Edit {
			kind = "edits"
		}
		fmt.Fprintf(&b, "- %s (%s, %s)", sm.Name, kind, e.member(sm.Name).state)
		if first {
			if d := Summary(sm); d != "" {
				b.WriteString(": " + d)
			}
		}
		b.WriteString("\n")
	}
	if first && e.spec.FlowGiven {
		fmt.Fprintf(&b, "\nThe suggested plan is %s. You may depart from it.\n", e.spec.Flow())
	}
	left := e.spec.Rounds() - e.rounds
	if left <= 0 {
		b.WriteString("\nThis is your last turn: call finish with the final report. Nothing more can be assigned.")
	} else {
		fmt.Fprintf(&b, "\nTurns left after this one: %d.", left)
	}
	return b.String()
}
