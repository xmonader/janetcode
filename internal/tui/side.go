package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/prompt"
)

// /side is a conversation beside the main one (agent.Side). The window
// shows its transcript in place of the main one, which is put back as it
// was when the side conversation is left. Nothing of it is saved.

type sideState struct {
	conv  *agent.Side
	queue *eventQueue

	// The main view as it was left.
	main   *transcript
	offset int
	pinned bool
	draft  string
	ghost  string // the suggested next prompt

	running bool
	cancel  context.CancelFunc
	started time.Time
	// preview is what /side keep has shown and would add; a second keep
	// adds it.
	preview string
	// escAt is when esc was pressed on an empty prompt: a second soon
	// after leaves.
	escAt time.Time
}

type sideFlushMsg struct{ s *sideState }

type sideDoneMsg struct {
	s   *sideState
	err error
}

const (
	sideIntro    = "side conversation: it starts from the conversation so far, can only read, and nothing in it enters the main one · /side done discards it · /side keep brings the last answer back"
	sideEscArmed = "esc again discards the side conversation"
)

// sideCommands are what still works inside: none of them reads or changes
// the main conversation, the session or the model in use.
var sideCommands = map[string]bool{"/side": true, "/quit": true, "/help": true, "/vim": true}

// sideKeys are the prompt actions that act on the main turn or on the
// settings the side conversation was opened with.
var sideKeys = map[keymap.Action]bool{
	keymap.Steer: true, keymap.ModeCycle: true, keymap.Agents: true, keymap.Effort: true,
	keymap.NextFavorite: true, keymap.Background: true, keymap.CopyCode: true,
}

// runAction runs a prompt key's action, unless a side conversation is
// open and the action belongs to the main one.
func (m *model) runAction(a keymap.Action, msg tea.KeyMsg) (tea.Cmd, bool) {
	if m.side != nil && sideKeys[a] {
		m.note("not in a side conversation · /side done leaves it")
		m.refresh(false)
		return nil, true
	}
	return actionKeys[a](m, msg)
}

func (m *model) sideCommand(arg string) tea.Cmd {
	if m.side == nil {
		return m.openSide(arg)
	}
	switch arg {
	case "":
		m.transcript.info("you are in a side conversation: nothing here enters the main one · /side done discards it · /side keep brings the last answer back")
	case "done":
		m.leaveSide("side conversation discarded")
		return m.sendQueued()
	case "keep":
		return m.keepSide()
	default:
		return m.askSide(arg)
	}
	m.refresh(false)
	return nil
}

func (m *model) openSide(arg string) tea.Cmd {
	switch {
	case arg == "done" || arg == "keep":
		m.note("not in a side conversation · /side starts one")
	case m.limit.wait.Pending():
		m.transcript.errorf("/side waits: a turn is due when the limit resets (esc cancels the wait)")
	default:
		conv, err := m.opts.Agent.OpenSide()
		if err != nil {
			m.transcript.errorf("/side: %v", err)
			break
		}
		s := &sideState{conv: conv, main: m.transcript, offset: m.viewport.YOffset, pinned: m.pinned,
			draft: m.input.Value(), ghost: m.followup}
		s.queue = &eventQueue{send: func(tea.Msg) { m.send(sideFlushMsg{s}) }}
		m.side = s
		m.followup, m.status = "", ""
		m.transcript = newTranscriptStyled(s.main.styleName, m.styles)
		m.transcript.cwd = s.main.cwd
		m.transcript.info(sideIntro)
		m.resetView()
		if arg != "" {
			return m.askSide(arg)
		}
	}
	m.refresh(false)
	return nil
}

// resetView forgets what belongs to the transcript that was on screen.
func (m *model) resetView() {
	m.fbar, m.drag, m.click = nil, drag{}, clicks{}
	m.lastContent = ""
	m.repin()
	m.layout()
}

func (m *model) askSide(text string) tea.Cmd {
	s := m.side
	switch {
	case s.running:
		m.setInput(text)
		m.note("the side answer is still coming · esc cancels it")
		m.refresh(false)
		return nil
	case strings.HasPrefix(text, "!"):
		m.transcript.errorf("!commands run in the main conversation · /side done leaves the side one")
		m.refresh(false)
		return nil
	}
	s.preview, m.status = "", ""
	m.transcript.user(text)
	expanded, atts := prompt.ExpandMentions(m.opts.Cwd, m.inflatePastes(text))
	blocks := append([]llm.Block{{Type: llm.BlockText, Text: expanded}}, prompt.ImageBlocks(atts)...)
	ctx, cancel := context.WithCancel(m.life)
	s.running, s.cancel, s.started = true, cancel, time.Now()
	send := m.send
	m.repin()
	m.refresh(false)
	go func() {
		defer cancel()
		err := s.conv.Ask(ctx, blocks, s.queue.push)
		send(sideDoneMsg{s: s, err: err})
	}()
	return m.spinner.Tick
}

// updateSide draws what the open side conversation sends. Messages from
// one already left are dropped.
func (m *model) updateSide(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case sideFlushMsg:
		if msg.s == m.side {
			m.drainSide()
			m.refresh(false)
		}
		return m.scheduleFlash(), true
	case sideDoneMsg:
		if msg.s != m.side {
			return nil, true
		}
		m.drainSide()
		m.side.running = false
		switch {
		case errors.Is(msg.err, context.Canceled):
			m.transcript.abortUnfinished("cancelled")
			m.transcript.info("cancelled")
		case msg.err != nil:
			m.transcript.abortUnfinished("failed")
			m.transcript.errorf("side: %v", msg.err)
		}
		m.transcript.finishTurn()
		m.refresh(false)
		return nil, true
	}
	return nil, false
}

func (m *model) drainSide() {
	for _, ev := range m.side.queue.drain() {
		m.transcript.apply(ev)
	}
}

// keepSide shows what keeping would add, and adds it when asked again.
func (m *model) keepSide() tea.Cmd {
	s := m.side
	answer := s.conv.LastAnswer()
	switch {
	case s.running:
		m.note("wait for the answer, then /side keep")
	case answer == "":
		m.transcript.errorf("nothing to keep yet: ask something first, or /side done")
	default:
		note := s.conv.KeepNote(answer)
		if note != s.preview {
			s.preview = note
			m.transcript.info("this would be added to the main conversation, for its next turn:\n\n" + note + "\n\n/side keep again adds it and returns · /side done discards it")
			break
		}
		s.conv.Keep(note)
		m.leaveSide("kept the answer for your next turn")
		m.transcript.info("kept from a side conversation, for your next turn:\n" + note)
		m.repin()
		m.refresh(false)
		return m.sendQueued()
	}
	m.refresh(false)
	return nil
}

// leaveSide drops the side conversation and puts the main view back. The
// caller then sends what was held for the main conversation meanwhile.
func (m *model) leaveSide(note string) {
	s := m.side
	if s.cancel != nil {
		s.cancel()
	}
	m.side = nil
	m.transcript = s.main
	m.followup = s.ghost
	m.resetView()
	m.setInput(s.draft)
	m.pinned = s.pinned
	m.refresh(false)
	if !s.pinned {
		m.viewport.SetYOffset(s.offset)
	}
	m.note(note)
}

// sideEscape is esc at the prompt with nothing to cancel or clear: twice
// leaves, so that the esc that stopped an answer does not also lose it.
func (m *model) sideEscape() tea.Cmd {
	if time.Since(m.side.escAt) < quitArmWindow {
		m.leaveSide("side conversation discarded")
		return m.sendQueued()
	}
	m.side.escAt = time.Now()
	m.note(sideEscArmed)
	m.refresh(false)
	return nil
}

func (m *model) cancelSide() {
	m.side.cancel()
	m.note("cancelling the side answer…")
	m.refresh(false)
}

// onMain handles a message meant for the main conversation while the side
// one is on screen: what it prints goes to the main transcript.
func (m *model) onMain(msg tea.Msg, h func(tea.Msg) (tea.Cmd, bool)) (tea.Cmd, bool) {
	// A permission prompt may be the side conversation's own, and stays
	// with what is on screen.
	if _, asks := msg.(permissionMsg); asks || m.side == nil {
		return h(msg)
	}
	s, shown, offset := m.side, m.transcript, m.viewport.YOffset
	m.transcript = s.main
	cmd, handled := h(msg)
	if m.side == s {
		s.main, m.transcript = m.transcript, shown
		if handled {
			m.lastContent = ""
			m.refresh(false)
			if !m.pinned {
				m.viewport.SetYOffset(offset)
			}
		}
	}
	return cmd, handled
}

// sideTitle writes the side conversation's name into the top border of the
// input box, where it stays while the prompt is typed into.
func (m *model) sideTitle(box lipgloss.Style, rendered string) string {
	top, rest, _ := strings.Cut(rendered, "\n")
	width := lipgloss.Width(top)
	b := box.GetBorderStyle()
	title := " side conversation · /side done leaves "
	if lipgloss.Width(title) > width-4 {
		title = " side "
	}
	fill := width - 3 - lipgloss.Width(title)
	if fill < 0 {
		return rendered
	}
	edge := lipgloss.NewStyle().Foreground(box.GetBorderTopForeground())
	return edge.Render(b.TopLeft+b.Top) + m.styles.warn.Bold(true).Render(title) +
		edge.Render(strings.Repeat(b.Top, fill)+b.TopRight) + "\n" + rest
}
