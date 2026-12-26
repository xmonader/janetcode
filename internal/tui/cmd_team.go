package tui

import (
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/cmdresult"
)

// teamNews holds what a running team says until the next tick shows it.
// The team must not send into the program's loop itself: the loop may be
// waiting for that team to stop (/clear, /resume).
type teamNews struct {
	mu    sync.Mutex
	lines []string
}

func (n *teamNews) add(line string) {
	n.mu.Lock()
	n.lines = append(n.lines, line)
	n.mu.Unlock()
}

func (n *teamNews) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	lines := n.lines
	n.lines = nil
	return lines
}

// showTeamNews puts what the team said into the transcript, and reports
// whether there was anything.
func (m *model) showTeamNews() bool {
	lines := m.team.take()
	for _, l := range lines {
		// A roster is several lines; a note is one.
		if strings.Contains(l, "\n") {
			m.transcript.info(l)
		} else {
			m.note(l)
		}
	}
	return len(lines) > 0
}

type teamResultMsg cmdresult.Result

// teamCommand is /team. Starting one checks the project out, so it runs
// off the loop.
func (m *model) teamCommand(arg string) tea.Cmd {
	ag, life := m.opts.Agent, m.life
	if verb, _, _ := strings.Cut(strings.TrimSpace(arg), " "); verb == "run" {
		return func() tea.Msg { return teamResultMsg(ag.TeamCommand(life, arg)) }
	}
	m.showResult(ag.TeamCommand(life, arg), nil)
	return nil
}
