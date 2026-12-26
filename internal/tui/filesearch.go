package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/prompt"
)

// fileIndexMsg says the list of files an @mention searches is ready.
type fileIndexMsg struct{}

// awaitFileIndex redraws the completion menu once the first walk of the
// working directory ends: the walk runs in the background and no key may
// follow to redraw it.
func (m *model) awaitFileIndex() tea.Cmd {
	ready := prompt.Indexing(m.opts.Cwd)
	if ready == nil || m.indexWait {
		return nil
	}
	m.indexWait = true
	return func() tea.Msg {
		<-ready
		return fileIndexMsg{}
	}
}
