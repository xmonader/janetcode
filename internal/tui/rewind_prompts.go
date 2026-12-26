// esc esc: edit and resend an earlier prompt. The list and the choice after
// it change nothing; the cut is made by the agent functions the web's "Edit
// & resend" uses, so the session file keeps what was cut off.
package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// checkpointsRow is the last row of the prompt list: the way on to the
// checkpoint list, which restores files and leaves the conversation alone.
const checkpointsRow = "checkpoints"

// openPromptRewind lists the earlier prompts, newest first. With none to
// rewind to it goes straight to the checkpoint list.
func (m *model) openPromptRewind() tea.Cmd {
	ag := m.opts.Agent
	prompts, compacted := ag.RewindPrompts()
	haveCheckpoints := len(ag.Checkpoints()) > 0
	if len(prompts) == 0 {
		if haveCheckpoints {
			return m.openCheckpoints()
		}
		if compacted {
			m.note("no earlier prompt to edit: a compaction folded them away")
		} else {
			m.note("no earlier prompt to edit")
		}
		m.refresh(false)
		return nil
	}
	var rows []row
	for i := len(prompts) - 1; i >= 0; i-- {
		p := prompts[i]
		shown, _ := secret.Redact(p.Text)
		shown = sanitize(textfmt.OneLine(shown))
		when := "earlier"
		if !p.When.IsZero() {
			when = textfmt.Age(time.Since(p.When)) + " ago"
		}
		rows = append(rows, row{key: shown, name: strconv.Itoa(p.N), cells: []string{when, textfmt.Clip(shown, 200)}})
	}
	if haveCheckpoints {
		rows = append(rows, row{key: checkpointsRow + " files restore", name: checkpointsRow, cells: []string{"/checkpoints", "restore files without cutting the conversation"}})
	}
	hint := "enter picks a prompt to edit and resend · nothing changes until you choose how"
	if compacted {
		hint = "prompts from before a compaction cannot be rewound to · " + hint
	}
	return m.openPicker(&picker{
		title: "Edit an earlier prompt",
		hint:  hint,
		rows:  rows,
		choose: func(r row, _ string) tea.Cmd {
			if r.name == checkpointsRow {
				return m.openCheckpoints()
			}
			n, err := strconv.Atoi(r.name)
			if err != nil {
				return nil
			}
			return m.chooseRewind(n)
		},
	})
}

// rewindPrompt finds prompt n again. A turn can start while a list is open
// (a /loop firing, a finished job), so what was listed is checked before it
// is acted on.
func (m *model) rewindPrompt(n int) (agent.RewindPrompt, bool) {
	if !m.turn.running {
		prompts, _ := m.opts.Agent.RewindPrompts()
		for _, p := range prompts {
			if p.N == n {
				return p, true
			}
		}
	}
	m.transcript.errorf("the conversation has changed since the list was opened; nothing was cut")
	m.refresh(false)
	return agent.RewindPrompt{}, false
}

// chooseRewind asks what goes back with the prompt. Esc returns to the list.
func (m *model) chooseRewind(n int) tea.Cmd {
	p, ok := m.rewindPrompt(n)
	if !ok {
		return nil
	}
	rows := []row{{key: "conversation only", name: "conversation", cells: []string{"conversation only", "files stay as they are"}}}
	if turn := m.opts.Agent.RewindFilesTurn(p.Turn); turn > 0 {
		rows = append(rows, row{key: "conversation and files", name: "files", cells: []string{"conversation and files", fmt.Sprintf("work tree back to before turn %d", turn)}})
	}
	shown, _ := secret.Redact(p.Text)
	return m.openPicker(&picker{
		title: "Rewind to before this prompt",
		hint:  textfmt.Clip(sanitize(textfmt.OneLine(shown)), 200),
		rows:  rows,
		choose: func(r row, _ string) tea.Cmd {
			now, ok := m.rewindPrompt(n)
			if !ok || now.Text != p.Text {
				return nil
			}
			if r.name == "files" {
				return m.rewindWithFiles(now)
			}
			m.cutBefore(now)
			return nil
		},
		cancel: func() { m.openPromptRewind() },
	})
}

// promptRewindMsg carries the file restore of a rewind back to the UI.
type promptRewindMsg struct {
	prompt agent.RewindPrompt
	rep    agent.UndoReport
	err    error
}

// rewindWithFiles restores the files off the UI goroutine, as /undo apply
// does; the conversation is cut only once that has worked. Edits made
// since the turns refuse the restore, so nothing is forced here.
func (m *model) rewindWithFiles(p agent.RewindPrompt) tea.Cmd {
	ag, send, cwd := m.opts.Agent, m.send, m.opts.Cwd
	turn := ag.RewindFilesTurn(p.Turn)
	if turn == 0 {
		m.transcript.errorf("no checkpoint covers that prompt any more; nothing was cut")
		m.refresh(false)
		return nil
	}
	ctx := m.startSideWork(fmt.Sprintf("restoring the files to before turn %d", turn))
	go func(ctx context.Context) {
		msg := promptRewindMsg{prompt: p}
		// When the prompt's own turn has the checkpoint the conversation
		// goes back with it, as in the web; a later turn's restores files
		// only, and the cut below is made at the prompt.
		if _, msg.err = ag.UndoToTurn(ctx, cwd, turn, turn != p.Turn); msg.err == nil {
			msg.rep, msg.err = ag.ApplyPendingUndo(ctx, false)
		}
		send(msg)
	}(ctx)
	m.refresh(false)
	return m.spinner.Tick
}

func (m *model) finishPromptRewind(msg promptRewindMsg) tea.Cmd {
	if msg.err != nil {
		m.transcript.errorf("restoring files: %v\nthe conversation was not cut", msg.err)
		return m.endSideWork(false)
	}
	m.cutBefore(msg.prompt)
	m.transcript.info(agent.FormatUndoReport(msg.rep))
	return m.endSideWork(true)
}

// cutBefore drops the conversation from prompt p on, redraws it, and puts
// p in the composer, above anything typed while the files were restored.
func (m *model) cutBefore(p agent.RewindPrompt) {
	ag := m.opts.Agent
	typed := 0
	for _, msg := range ag.MessagesSnapshot() {
		if session.RealUser(msg) {
			typed++
		}
	}
	// A restore of the prompt's own turn has already cut it.
	if typed >= p.N {
		if _, err := ag.RewindBeforeUser(p.N); err != nil {
			m.transcript.errorf("%v", err)
			m.refresh(false)
			return
		}
	}
	m.transcript = newTranscriptStyled(m.transcript.styleName, m.styles)
	m.transcript.cwd = m.opts.Cwd
	m.transcript.banner(m.welcome(""))
	m.transcript.loadHistory(ag.MessagesSnapshot())
	m.lastTurn, m.lastTurnTokens, m.lastVerdict = "", "", ""
	text := p.Text
	if bigPaste(text) {
		text = m.storePaste(text)
	}
	if draft := strings.TrimSpace(m.input.Value()); draft != "" {
		text += "\n\n" + draft
	}
	m.hist.leave()
	m.setInput(text)
	m.note("rewound to before that prompt · edit it and send · the cut part stays in the session file")
	m.repin()
	m.refresh(false)
}
