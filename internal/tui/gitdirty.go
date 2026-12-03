package tui

import (
	"context"
	"os/exec"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// gitDirtyMsg carries the answer of one "git status" run back to the UI.
type gitDirtyMsg struct{ dirty bool }

// gitStatusTimeout bounds one status run. On a huge tree or a slow
// network mount git can take seconds; the marker is a courtesy and must
// never hold anything up, so a run that overruns just leaves the last
// known state in place.
const gitStatusTimeout = 3 * time.Second

// checkDirty asks, off the UI goroutine, whether the working tree has
// uncommitted changes. It is called when something may have changed that
// (a turn that edited files, the window regaining focus), never per
// frame: View only reads m.dirty. At most one run is in flight; a request
// that arrives meanwhile is dropped, since the run in flight will answer
// for a moment no earlier than the one that asked.
func (m *model) checkDirty() tea.Cmd {
	if m.branch == "" || m.dirtyBusy {
		return nil
	}
	m.dirtyBusy = true
	cwd := m.opts.Cwd
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitStatusTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, "git", "-C", cwd, "status", "--porcelain").Output()
		if err != nil {
			// Not a repo, git missing or too slow: keep the plain branch.
			return gitDirtyMsg{dirty: false}
		}
		return gitDirtyMsg{dirty: len(out) > 0}
	}
}
