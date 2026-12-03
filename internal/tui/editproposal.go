package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/diff"
)

// Editing a change before approving it: at the prompt for an edit_file or
// write_file call, e opens the file as the call would leave it in
// $VISUAL/$EDITOR. What the user saves becomes the change on offer (the
// prompt's diff is redrawn from it), and approving then writes the user's
// version instead of the model's; the agent tells the model so. The agent
// attaches the proposed file only for those two tools (see
// agent.ToolCall.Proposal), so the key is offered nowhere else.

// proposalEditedMsg is the editor having exited over a proposed file.
type proposalEditedMsg struct {
	// reply names the prompt the edit belongs to: it may have been
	// answered, or its turn cancelled, while the editor had the terminal.
	reply chan verdict
	path  string
	err   error
}

// canEditProposal says the prompt on screen offers e.
func (m *model) canEditProposal() bool {
	return m.pending != nil && !m.denying && m.pending.call.Proposal != nil
}

// proposalText is what the prompt is offering to write now: the user's
// version once there is one, the model's until then.
func (p *permissionMsg) proposalText() string {
	if p.edited != nil {
		return *p.edited
	}
	return p.call.Proposal.After
}

// keyEditProposal opens the proposed file in the editor, through the same
// runner ctrl+x ctrl+e uses for the composer. The temporary file keeps the
// real file's extension so the editor highlights it as what it is.
func (m *model) keyEditProposal() tea.Cmd {
	p := m.pending
	f, err := os.CreateTemp("", "janetcode-proposal-*"+filepath.Ext(p.call.Proposal.Path))
	if err != nil {
		m.note("editor: " + err.Error() + " · nothing changed")
		m.refresh(false)
		return nil
	}
	_, werr := f.WriteString(p.proposalText())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
		m.note("editor: " + werr.Error() + " · nothing changed")
		m.refresh(false)
		return nil
	}
	argv := append(editorCommand(os.Getenv), f.Name())
	c := exec.Command(argv[0], argv[1:]...)
	path, reply := f.Name(), p.reply
	run := m.runEditor
	if run == nil {
		run = tea.ExecProcess
	}
	m.turn.setPhase("waiting for your editor")
	return run(c, func(err error) tea.Msg { return proposalEditedMsg{reply: reply, path: path, err: err} })
}

// proposalEdited takes the user's version into the prompt it came from.
// Nothing is written here: the prompt stays up with the new diff, and the
// usual keys answer it.
func (m *model) proposalEdited(msg proposalEditedMsg) {
	defer os.Remove(msg.path)
	defer m.refresh(false)
	if m.pending == nil || m.pending.reply != msg.reply {
		m.note("the prompt was answered while the editor was open · your version was not used")
		return
	}
	if c := m.pending.ctx; c != nil && c.Err() != nil {
		// The turn it belongs to was cancelled meanwhile: nobody will
		// read an answer to this prompt, so an edit taken into it would
		// only look accepted.
		m.note("the turn ended while the editor was open · your version was not used")
		return
	}
	m.turn.setPhase("waiting for your approval")
	if msg.err != nil {
		m.note("editor: " + msg.err.Error() + " · the change on offer is unchanged")
		return
	}
	data, err := os.ReadFile(msg.path)
	if err != nil {
		m.note("editor: " + err.Error() + " · the change on offer is unchanged")
		return
	}
	p := m.pending
	prop := p.call.Proposal
	was := p.proposalText()
	text := string(data)
	// One that saves CRLF turns every line ending over, and most editors
	// end the file with a newline whether or not it had one (vim's
	// fixeol). Neither is a change the user made, and either would be
	// written as one; a final newline the user really wants is the rarer
	// case, and is one more edit away.
	if !strings.Contains(was, "\r\n") {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if !strings.HasSuffix(was, "\n") {
		text = strings.TrimSuffix(text, "\n")
	}
	switch text {
	case was:
		m.note("no change in the editor · the prompt is as it was")
		return
	case prop.After:
		// Edited back to exactly what the model proposed: that is the
		// model's change again, and the model must not be told otherwise.
		p.edited = nil
		m.showPendingPreview(p.modelPreview)
		m.note("back to the model's version · y writes it")
		return
	case prop.Before:
		// Approving that would write the file as it already is; the
		// answer that means "none of this" is n.
		m.note("your version leaves the file as it is · n denies the call, e edits again")
		return
	}
	if p.edited == nil {
		p.modelPreview = p.call.Preview
	}
	p.edited = &text
	preview := diff.Unified(relTo(m.opts.Cwd, prop.Path), prop.Before, text, 3)
	if preview == "" {
		preview = "(only the newline at the end of the file changes)"
	}
	m.showPendingPreview(preview)
	m.note("your version is on offer · y writes it instead of the model's · e edits again")
}

// showPendingPreview makes preview the diff the prompt and its transcript
// entry show.
func (m *model) showPendingPreview(preview string) {
	m.pending.call.Preview = preview
	if e := m.transcript.findTool(m.pending.call.ID); e != nil {
		e.call.Preview = preview
		e.rendered, e.final = "", false
	}
}
