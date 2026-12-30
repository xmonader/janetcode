package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/cmdresult"
)

// The plan strip sits under the header for as long as the model has a
// todo list. It is not an overlay: the conversation stays in view, and
// each rewrite of the plan (a step marked off, a new step added) is
// drawn on the next frame. A short window collapses it to one line; a
// tight one hides it so the transcript keeps the rows.

const (
	planCapNormal  = 5 // tally + up to four steps
	planCapCompact = 1
)

// planTodos is the plan as the strip and /todos draw it. Its steps are
// the model's text, which can carry what a file it read told it to
// write; with control characters left in, an escape sequence in a step
// (clear the screen, set the clipboard with OSC 52) went to the terminal
// to be obeyed rather than shown.
func (m *model) planTodos() []agent.Todo {
	if m.opts.Agent == nil {
		return nil
	}
	todos := m.opts.Agent.Todos()
	for i := range todos {
		todos[i].Text = sanitize(todos[i].Text)
		if b := todos[i].BlockedBy; len(b) > 0 {
			clean := make([]string, len(b))
			for j, s := range b {
				clean[j] = sanitize(s)
			}
			todos[i].BlockedBy = clean
		}
	}
	return todos
}

// planMark is a step's tick box; plain mode spells it in ASCII.
func (m *model) planMark(status string) string {
	switch {
	case status == agent.TodoDone && m.opts.Plain:
		return "[x]"
	case status == agent.TodoDone:
		return "✓"
	case status == agent.TodoDoing && m.opts.Plain:
		return "[>]"
	case status == agent.TodoDoing:
		return "▸"
	case m.opts.Plain:
		return "[ ]"
	}
	return "○"
}

func (m *model) planHeight() int {
	if m.mode().blocked() {
		return 0
	}
	return len(m.planLines())
}

func (m *model) planLines() []string {
	todos := m.planTodos()
	if len(todos) == 0 || m.tight() {
		return nil
	}
	w := m.width - m.gutter()
	if w < 20 {
		w = 20
	}
	done, doing := 0, ""
	for _, t := range todos {
		if t.Done() {
			done++
		}
		if t.Status == agent.TodoDoing {
			doing = t.Text
		}
	}
	tally := fmt.Sprintf("plan  %d of %d done", done, len(todos))
	if m.compactMode() {
		line := tally
		if doing != "" {
			line += "  ·  " + m.planMark(agent.TodoDoing) + " " + doing
		}
		return []string{truncateLine(line, w)}
	}
	lines := []string{m.styles.key.Render(tally)}
	shown := selectPlanSteps(todos, planCapNormal-1)
	for _, t := range shown {
		mark, st := m.planMark(t.Status), m.styles.dim
		switch t.Status {
		case agent.TodoDone:
			st = m.styles.ok
		case agent.TodoDoing:
			st = m.styles.warn
		}
		line := st.Render(mark) + " " + t.Text
		if len(t.BlockedBy) > 0 && !t.Done() {
			line += m.styles.faint.Render("  after " + strings.Join(t.BlockedBy, "; "))
		}
		lines = append(lines, truncateLine(line, w))
	}
	if extra := len(todos) - len(shown); extra > 0 {
		lines[0] = m.styles.key.Render(tally) + m.styles.faint.Render(fmt.Sprintf("  ·  %d more in /todos", extra))
	}
	return lines
}

// selectPlanSteps keeps the in-progress step, the last completed one,
// and the next pending ones, so a long plan still shows where it is.
func selectPlanSteps(todos []agent.Todo, cap int) []agent.Todo {
	if len(todos) <= cap {
		return todos
	}
	var doing, pending, done []agent.Todo
	for _, t := range todos {
		switch t.Status {
		case agent.TodoDoing:
			doing = append(doing, t)
		case agent.TodoDone:
			done = append(done, t)
		default:
			pending = append(pending, t)
		}
	}
	out := doing
	if len(done) > 0 && len(out) < cap {
		out = append([]agent.Todo{done[len(done)-1]}, out...)
	}
	for _, t := range pending {
		if len(out) >= cap {
			break
		}
		out = append(out, t)
	}
	if len(out) < cap {
		for i := len(done) - 2; i >= 0 && len(out) < cap; i-- {
			out = append([]agent.Todo{done[i]}, out...)
		}
	}
	return out
}

func (m *model) planView() string {
	lines := m.planLines()
	if len(lines) == 0 {
		return ""
	}
	out := strings.Join(lines, "\n")
	if g := m.gutter(); g > 0 {
		out = indent(out, strings.Repeat(" ", g))
	}
	return onLines(m.styles.surf.block, out, m.width)
}

// planCommand is the terminal's half of /plan: it parses nothing the
// core does not already parse, hands the argument to agent.PlanCommand
// and renders what comes back. The one thing it decides for itself is
// whether a turn is running, which the core cannot see.
func (m *model) planCommand(arg string) tea.Cmd {
	if a := strings.TrimSpace(arg); m.turn.running && (a == "approve" || a == "go" || a == "execute") {
		m.transcript.errorf("wait for the plan to finish")
		m.refresh(false)
		return nil
	}
	res, err := m.opts.Agent.PlanCommand(arg, m.turn.running)
	if err == nil && res.Fresh {
		return m.startFreshPlan(res)
	}
	m.showResult(res, err)
	m.refresh(false)
	if err == nil && res.Handover != "" {
		return m.submit(res.Handover)
	}
	return nil
}

// startFreshPlan is /plan approve fresh: the /clear path, then the plan as
// the new session's first prompt.
func (m *model) startFreshPlan(res cmdresult.Result) tea.Cmd {
	if !m.opts.Agent.KeepSpend(m.newSession) {
		m.opts.Agent.SetPlanMode(true) // nothing was carried out
		m.refresh(false)
		return nil
	}
	m.showResult(res, nil)
	m.refresh(false)
	// The plan is file text, not typing: its @words attach nothing and its
	// hosts are not hosts the user named.
	m.markDisk(res.Handover)
	return m.submit(res.Handover)
}
