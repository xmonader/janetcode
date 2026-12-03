package tui

import (
	"context"
	"errors"
	"fmt"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
	"github.com/xmonader/janetcode/internal/textfmt"
	"github.com/xmonader/janetcode/internal/tool"
)

// Typing into a running command. A command that stops to ask something —
// a y/n, a passphrase — used to be answerable only by the model (the job
// tool) or by /jobs stdin, which goes through the composer: the answer
// landed in the prompt history and on screen, which is no place for a
// password. The shell-input key opens a one-line field of its own in the
// composer's place; enter sends the line and a newline to the command,
// tab shows or hides what is typed (hidden to start: it is most often a
// password), esc closes. The line is never remembered, noted, or shown:
// the status says only that input was sent.
//
// The target is the foreground command first (the model's, or a !command
// the user ran), since that is the one on screen. A foreground command
// that asked a question has usually become a job by the time anyone
// types — the bash tool hands a blocked prompt to the jobs registry
// within a second — so the newest running job that takes input comes
// next. The target is fixed when the field opens: a password typed for
// one command must not go to another the model started meanwhile. The
// one move it follows is its own command becoming a job, which is the
// same process.

// shellInputState is the open field. It is not the composer, so nothing
// typed here can reach the prompt history or a draft.
type shellInputState struct {
	field  textinput.Model
	secret bool
	target shellTarget
}

// shellTarget is the command a line would go to.
type shellTarget struct {
	fg      *tool.Running // set for a foreground command
	id      int
	job     bool
	command string
	pid     int
}

func (t shellTarget) label() string {
	cmd := textfmt.OneLine(t.command)
	if t.job {
		return fmt.Sprintf("job %d `%s`", t.id, cmd)
	}
	return "`" + cmd + "`"
}

// shellTarget finds what typed input would go to, or reports none.
func (m *model) shellTarget() (shellTarget, bool) {
	for _, r := range []*tool.Running{m.opts.Running, m.bangRunning} {
		list := r.List()
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Input {
				return shellTarget{fg: r, id: list[i].ID, command: list[i].Command, pid: list[i].Pid}, true
			}
		}
	}
	if m.opts.Jobs != nil {
		list := m.opts.Jobs.Running()
		for i := len(list) - 1; i >= 0; i-- {
			if m.opts.Jobs.AcceptsInput(list[i].ID) {
				return shellTarget{id: list[i].ID, job: true, command: list[i].Command, pid: list[i].Pid}, true
			}
		}
	}
	return shellTarget{}, false
}

// liveTarget is the pinned target as it stands now: still taking input,
// or the job its foreground command became (matched by process, since
// the job is that same process), or nothing.
func (m *model) liveTarget(t shellTarget) (shellTarget, bool) {
	if t.job {
		return t, m.opts.Jobs != nil && m.opts.Jobs.AcceptsInput(t.id)
	}
	for _, f := range t.fg.List() {
		if f.ID == t.id && f.Input {
			return t, true
		}
	}
	if m.opts.Jobs != nil && t.pid != 0 {
		for _, j := range m.opts.Jobs.Running() {
			if j.Pid == t.pid && m.opts.Jobs.AcceptsInput(j.ID) {
				return shellTarget{id: j.ID, job: true, command: j.Command, pid: j.Pid}, true
			}
		}
	}
	return shellTarget{}, false
}

// foregroundTakesInput reports whether a foreground command could be
// typed into right now, which is when the status line offers the key.
// It runs on every frame of a turn, so it asks only the foreground
// registries, not every job's process.
func (m *model) foregroundTakesInput() bool {
	for _, r := range []*tool.Running{m.opts.Running, m.bangRunning} {
		for _, f := range r.List() {
			if f.Input {
				return true
			}
		}
	}
	return false
}

// keyShellInput opens the field, when there is something to type into.
func (m *model) keyShellInput(tea.KeyMsg) (tea.Cmd, bool) {
	t, ok := m.shellTarget()
	if !ok {
		m.status = "no running command is taking input"
		m.refresh(false)
		return nil, true
	}
	f := textinput.New()
	f.Prompt = ""
	f.CharLimit = 4096
	f.EchoMode = textinput.EchoPassword
	f.EchoCharacter = '•'
	f.Focus()
	m.shin = &shellInputState{field: f, secret: true, target: t}
	m.input.Blur()
	m.layout()
	m.refresh(false)
	return textinput.Blink, true
}

func (m *model) closeShellInput() {
	if m.shin == nil {
		return
	}
	m.shin.field.SetValue("")
	m.shin = nil
	m.input.Focus()
	m.layout()
}

// handleShellInputKey reads the keyboard while the field is open.
func (m *model) handleShellInputKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	s := m.shin
	if !msg.Paste {
		switch keyName(msg) {
		case "esc", "ctrl+c":
			m.closeShellInput()
			m.status = "input closed · nothing sent"
			m.refresh(false)
			return nil, true
		case "tab":
			s.secret = !s.secret
			if s.secret {
				s.field.EchoMode = textinput.EchoPassword
			} else {
				s.field.EchoMode = textinput.EchoNormal
			}
			m.refresh(false)
			return nil, true
		case "enter":
			m.sendShellInput(s.field.Value())
			m.refresh(false)
			return nil, true
		}
	}
	var cmd tea.Cmd
	s.field, cmd = s.field.Update(msg)
	m.refresh(false)
	return cmd, true
}

// sendShellInput writes line to the target. The write runs on the UI
// goroutine, so it is bounded like /jobs stdin: a command that never
// reads must not freeze the window. Whatever happens, the line itself is
// cleared and never repeated in a message.
func (m *model) sendShellInput(line string) {
	m.shin.field.SetValue("")
	t, ok := m.liveTarget(m.shin.target)
	if !ok {
		m.closeShellInput()
		m.status = "the command is no longer taking input · nothing sent"
		return
	}
	ctx, cancel := context.WithTimeout(m.life, jobStdinTimeout)
	defer cancel()
	var err error
	if t.job {
		err = m.opts.Jobs.Write(ctx, t.id, line)
	} else {
		err = t.fg.WriteInput(ctx, t.id, line)
		if errors.Is(err, tool.ErrInputHanded) {
			// It became a job in the moment between finding it and
			// writing: that job, the same process, takes the line.
			if t2, ok := m.liveTarget(t); ok && t2.job {
				t = t2
				err = m.opts.Jobs.Write(ctx, t.id, line)
			}
		}
	}
	m.closeShellInput()
	if err != nil {
		m.status = "input not sent: " + err.Error()
		return
	}
	m.status = "(input sent to " + t.label() + ")"
}

// shellInputNotice is the reserved row above the field: where the line
// goes and the keys.
func (m *model) shellInputNotice() string {
	room := m.width - 4 - m.gutter()
	t, ok := m.liveTarget(m.shin.target)
	if !ok {
		return fitLine("  "+m.styles.warn.Render("the command is no longer taking input")+m.styles.faint.Render(" · esc closes"), room)
	}
	hide := "tab hides it"
	if m.shin.secret {
		hide = "tab shows it"
	}
	keys := " · enter sends · " + hide + " · esc closes"
	head := "type into "
	return fitLine("  "+m.styles.key.Render(head)+m.styles.dim.Render(truncateLine(t.label(), max(10, room-len(head)-len(keys)-2)))+m.styles.faint.Render(keys), room)
}

// shellInputLines is the field drawn in the composer box, padded to the
// box's height so the layout does not move under it.
func (m *model) shellInputLines() []string {
	prompt := m.styles.warn.Render("❯ ")
	m.shin.field.Width = max(1, m.width-8-m.gutter())
	lines := []string{prompt + m.shin.field.View()}
	for len(lines) < m.inputHeight() {
		lines = append(lines, "")
	}
	return lines
}

// shellInputHint is the status line's offer of the key, while a
// foreground command could take a line.
func (m *model) shellInputHint() string {
	if k := m.keys.First(keymap.ShellInput); k != "" && m.foregroundTakesInput() {
		return " · " + k + " types into it"
	}
	return ""
}
