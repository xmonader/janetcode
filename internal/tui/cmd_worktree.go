package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/trust"
	"github.com/xmonader/janetcode/internal/worktree"
)

// worktreeMsg and worktreeProgressMsg come back from the goroutine running
// worktree.CommandWith, which copies files and runs setup or teardown
// commands. The result is handled on the UI goroutine: only there can the
// session cd into the new checkout before queued prompts are released.
type worktreeMsg struct{ r worktree.Result }

type worktreeProgressMsg struct{ phase string }

func (m *model) worktreeCommand(arg string) tea.Cmd {
	ctx := m.startSideWork("worktree: running")
	var store trust.Store
	if m.opts.Hooks != nil {
		store = m.opts.Hooks.Trust
	}
	opts := worktree.CommandOpts{
		Store: store,
		Gate:  m.opts.TrustGate,
		Progress: func(line string) {
			m.send(worktreeProgressMsg{phase: line})
		},
	}
	cwd, send := m.opts.Cwd, m.send
	go func() {
		send(worktreeMsg{r: worktree.CommandWith(ctx, cwd, arg, opts)})
	}()
	m.refresh(false)
	return m.spinner.Tick
}

func (m *model) worktreeProgress(msg worktreeProgressMsg) tea.Cmd {
	m.turn.setPhase(textfmt.TruncateTo(msg.phase, 80))
	m.refresh(false)
	return nil
}

func (m *model) finishWorktree(msg worktreeMsg) tea.Cmd {
	switch {
	case msg.r.Err != nil:
		m.transcript.errorf("%v", msg.r.Err)
	case msg.r.Enter != "":
		m.transcript.info(msg.r.Text)
		m.cdCommand(msg.r.Enter)
	default:
		m.transcript.info(msg.r.Text)
	}
	cmd := m.endSideWork(msg.r.Err == nil)
	m.refresh(false)
	return cmd
}
