package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/secret"
)

// A message that holds a credential is not sent until the user says how:
// the value kept back, redacted, or sent as typed. Nothing of it reaches
// the model, the session or the prompt history before that.

// holdState is the message being held.
type holdState struct {
	found []secret.Finding
	// draft is what the composer held, paste chips and all; going back to
	// edit puts it back.
	draft  string
	shell  bool // a "!command"
	choice int
	// send carries on with the line the choice produced.
	send func(line string) tea.Cmd
}

type holdOption struct {
	choice      agent.SecretChoice // "" goes back to editing
	label, help string
}

// The first option is the one enter takes, so it is the one that sends the
// least; sending as typed is never the default.
func holdOptions(shell bool) []holdOption {
	if shell {
		return []holdOption{
			{agent.SecretByReference, "Keep it private", "run it as typed; the model is given a variable name in its place"},
			{agent.SecretRedacted, "Redact it", "run it as typed; the model is given [redacted] in its place"},
			{agent.SecretAsIs, "Run and share as typed", "the model is given the value"},
			{"", "Go back and edit", ""},
		}
	}
	return []holdOption{
		{agent.SecretByReference, "Keep it private", "saved for this session; the message names the variable and commands can use it"},
		{agent.SecretRedacted, "Send it redacted", "[redacted] is sent in its place"},
		{agent.SecretAsIs, "Send as is", "the model is given the value"},
		{"", "Go back and edit", ""},
	}
}

// promptSafe is text as it may be written down: the values the user chose
// not to send are replaced.
func (m *model) promptSafe(text string) string {
	if m.opts.Agent == nil {
		return text
	}
	return m.opts.Agent.PromptSecrets.Written(text)
}

// holdIfSecret holds text when sending it would send a credential, and
// reports that it did; send is called later unless the user goes back.
// attach says whether its @mentions would attach files.
func (m *model) holdIfSecret(text string, attach bool, send func(line string) tea.Cmd) bool {
	if m.opts.Agent == nil {
		return false
	}
	shell := strings.HasPrefix(text, "!")
	found := agent.FindSecrets(m.opts.Cwd, m.inflatePastes(text), attach && !shell)
	if len(found) == 0 {
		return false
	}
	m.holding = &holdState{found: found, draft: text, shell: shell, send: send}
	m.setInput("")
	m.input.Blur()
	m.refresh(false)
	return true
}

// decideHold closes the question with the highlighted option.
func (m *model) decideHold(choice agent.SecretChoice) tea.Cmd {
	h := m.holding
	m.holding = nil
	m.input.Focus()
	if choice == "" {
		// A cancelled turn may have handed queued messages back meanwhile.
		draft := h.draft
		if v := strings.TrimSpace(m.input.Value()); v != "" {
			draft = v + "\n\n" + draft
		}
		m.setInput(draft)
		m.refresh(false)
		return nil
	}
	vars := m.opts.Agent.PromptSecrets.Decide(h.found, choice)
	line := h.draft
	if !h.shell {
		// A command runs as typed; only what is shared of it changes. A
		// message whose value sits behind a paste chip is sent with the
		// chip opened out, so what is shown is what is sent.
		full := m.inflatePastes(line)
		if safe := m.promptSafe(full); safe != full {
			line = safe
		}
	}
	if len(vars) > 0 {
		m.note("saved for this session as $" + strings.Join(vars, ", $"))
	}
	cmd := h.send(line)
	m.refresh(false)
	return cmd
}

func (m *model) handleHoldKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	h := m.holding
	if msg.Paste {
		return nil, true
	}
	options := holdOptions(h.shell)
	switch keyName(msg) {
	case "up", "shift+tab":
		h.choice = (h.choice + len(options) - 1) % len(options)
	case "down", "tab":
		h.choice = (h.choice + 1) % len(options)
	case "enter":
		return m.decideHold(options[h.choice].choice), true
	case "esc", "ctrl+c":
		return m.decideHold(""), true
	}
	m.refresh(false)
	return nil, true
}

func (m *model) holdView(height int) string {
	h := m.holding
	w := modalBoxWidth(m.width)
	inner := w - 4
	var lines []string
	add := func(t string) { lines = append(lines, truncateLine(t, inner)) }
	// The kinds are the scanner's own words; no part of a value is shown.
	add(m.styles.key.Render("Not sent yet: this looks like it holds a credential"))
	add("")
	add(secret.Kinds(h.found))
	add("")
	for i, o := range holdOptions(h.shell) {
		mark, label := "  ", o.label
		if i == h.choice {
			mark, label = m.styles.accent.Render("› "), m.styles.accent.Render(o.label)
		}
		add(mark + label)
		if o.help != "" {
			add("    " + m.styles.dim.Render(o.help))
		}
	}
	add("")
	add(m.styles.faint.Render("↑↓ choose · enter confirms · esc goes back to editing"))
	box := m.styles.dialog.Width(w - 2).Render(strings.Join(lines, "\n"))
	return m.askPlace(box, height)
}
