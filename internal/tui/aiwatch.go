package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/aiwatch"
)

// --watch-ai: a comment the user saves in their editor, ending or
// starting with AI! or AI?, is sent as a message. internal/aiwatch says
// which comments are new; this side says when one may be sent.

// aiWatchEvery is how often the files are looked at.
var aiWatchEvery = time.Second

type aiWatch struct {
	w    *aiwatch.Watcher
	stop context.CancelFunc
	// held are the messages waiting for an approval or a dialog to close.
	held []string
	// disk marks the messages made from files, which submit sends without
	// the expansions typed text gets.
	disk map[string]bool
}

type aiWatchMsg struct {
	w   *aiwatch.Watcher
	res aiwatch.Result
}

func (m *model) startWatchAI() {
	m.stopWatchAI()
	ag := m.opts.Agent
	if ag == nil {
		return
	}
	w, err := aiwatch.New(m.opts.Cwd)
	if err != nil {
		m.transcript.errorf("--watch-ai: %v", err)
		return
	}
	ctx, cancel := context.WithCancel(m.life)
	m.ai.w, m.ai.stop = w, cancel
	ag.WatchCalls(w.AgentCall)
	send, every := m.send, aiWatchEvery
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
			if res := w.Poll(); ctx.Err() == nil && (len(res.Requests) > 0 || res.Note != "") {
				send(aiWatchMsg{w: w, res: res})
			}
		}
	}()
	m.note("watching for AI! and AI? comments in " + shortPath(m.opts.Cwd))
}

func (m *model) stopWatchAI() {
	if m.ai.w == nil {
		return
	}
	m.ai.stop()
	m.ai.w, m.ai.held = nil, nil
	m.opts.Agent.WatchCalls(nil)
}

// followWatchAI moves the watch with the session (/cd, /worktree).
func (m *model) followWatchAI() {
	if m.ai.w != nil && m.ai.w.Root() != m.opts.Cwd {
		m.startWatchAI()
		m.refresh(false)
	}
}

func (m *model) rebaselineAI() {
	if m.ai.w != nil {
		m.ai.w.Rebaseline()
		m.ai.held = nil
	}
}

func (m *model) receiveAI(msg aiWatchMsg) {
	if msg.w != m.ai.w {
		return // the watch it came from was stopped
	}
	if msg.res.Note != "" {
		m.note(msg.res.Note)
	}
	if len(msg.res.Requests) > 0 {
		// The tools run where /ssh or /docker put them; these files are
		// on this machine.
		if ws := m.opts.Workspace; ws != nil && !ws.Local() {
			m.note("AI comment not sent: the session's tools are on a remote workspace")
		} else {
			m.ai.held = append(m.ai.held, aiwatch.Message(msg.res))
			var at []string
			for _, c := range msg.res.Requests {
				at = append(at, fmt.Sprintf("%s:%d AI%c", c.Path, c.Line, c.Mark))
			}
			m.note("AI comment saved · " + strings.Join(at, ", "))
		}
	}
	m.refresh(false)
}

// deliverAI sends the oldest held message once nothing is waiting for the
// user. During a turn it queues, as a typed message does.
func (m *model) deliverAI() tea.Cmd {
	if len(m.ai.held) == 0 || m.side != nil || m.pending != nil || m.asking != nil || m.mode().modal() {
		return nil
	}
	text := m.ai.held[0]
	m.ai.held = m.ai.held[1:]
	m.markDisk(text)
	return m.submit(text)
}

// markDisk notes that text was made from what is in files, not typed.
func (m *model) markDisk(text string) {
	if m.ai.disk == nil {
		m.ai.disk = map[string]bool{}
	}
	m.ai.disk[text] = true
}
