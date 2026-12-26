package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/present"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/session"
)

const copyUsage = "usage: /copy [n | <file> | code [n] | all]"

// copyCommand is /copy: the last reply alone, n for an earlier one, a
// file name to write the last one there, "code [n]" for one of its code
// blocks (the last when n is left out), "all" for the conversation.
func (m *model) copyCommand(arg string) {
	// A refused copy must not leave the last one's "copied" standing
	// beside its error, reading as if this one worked.
	m.note("")
	f := strings.Fields(arg)
	switch {
	case len(f) == 0:
		m.copyLastReply()
	case f[0] == "code" && len(f) <= 2:
		n := 0
		if len(f) == 2 {
			v, err := strconv.Atoi(f[1])
			if err != nil || v < 1 {
				m.transcript.errorf("%s (n counts the last reply's code blocks from 1)", copyUsage)
				return
			}
			n = v
		}
		m.copyCodeBlock(n)
	case f[0] == "all" && len(f) == 1:
		m.copyConversation()
	case f[0] != "code" && f[0] != "all":
		if n, err := strconv.Atoi(arg); err == nil && n >= 1 {
			m.copyReply(n)
		} else if err != nil && looksLikeFile(arg) {
			m.writeReply(strings.TrimSpace(arg))
		} else {
			m.transcript.errorf("%s", copyUsage)
		}
	default:
		m.transcript.errorf("%s", copyUsage)
	}
}

func (m *model) lastReply() string {
	if m.opts.Agent == nil {
		return ""
	}
	return m.opts.Agent.LastAssistantText()
}

func (m *model) copyLastReply() {
	text := m.lastReply()
	if text == "" {
		m.transcript.errorf("no assistant reply to copy")
		return
	}
	m.copyOut(text, "last reply ("+strconv.Itoa(len(text))+" bytes)")
}

// copyCodeBlock copies the nth code block of the last reply, counted from
// its top, or its last block for n == 0: the one a reply ending "run this"
// means. The block comes out of the reply's markdown, fences off.
func (m *model) copyCodeBlock(n int) {
	text := m.lastReply()
	if text == "" {
		m.transcript.errorf("no assistant reply to copy a code block from")
		return
	}
	blocks := codeBlocks(text)
	switch {
	case len(blocks) == 0:
		m.transcript.errorf("the last reply has no code blocks")
		return
	case n > len(blocks):
		m.transcript.errorf("the last reply has %s; /copy code takes 1 to %d", plural(len(blocks), "code block"), len(blocks))
		return
	case n == 0:
		n = len(blocks)
	}
	block := blocks[n-1]
	m.copyOut(block, fmt.Sprintf("code block %d of %d (%s)", n, len(blocks), plural(strings.Count(block, "\n")+1, "line")))
}

// completeCopy offers /copy's words, and after "code" the last reply's
// blocks by number, each shown by its first line so the right one can be
// picked without counting fences.
func (m *model) completeCopy(partial string) []command {
	sub, rest, more := strings.Cut(partial, " ")
	if !more {
		var out []command
		for _, c := range []command{
			{name: "code", help: "the last code block of the last reply; code n the nth"},
			{name: "all", help: "the whole conversation as markdown"},
		} {
			if strings.HasPrefix(c.name, sub) {
				out = append(out, c)
			}
		}
		return out
	}
	if sub != "code" || strings.Contains(strings.TrimLeft(rest, " "), " ") {
		return nil
	}
	rest = strings.TrimLeft(rest, " ")
	var out []command
	for i, b := range codeBlocks(m.lastReply()) {
		n := strconv.Itoa(i + 1)
		if !strings.HasPrefix(n, rest) {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimSpace(b), "\n")
		out = append(out, command{name: n, help: plural(strings.Count(b, "\n")+1, "line") + " · " + sanitize(first)})
	}
	return out
}

// keyCopyCode is /copy code on a key: the block a reply ends with is the
// one most often wanted, and typing the command for it every time costs
// more than the copy saves.
func (m *model) keyCopyCode(tea.KeyMsg) (tea.Cmd, bool) {
	m.note("")
	m.copyCodeBlock(0)
	m.refresh(false)
	return nil, true
}

// copyConversation copies the conversation as markdown (see
// conversationMarkdown), with every credential-shaped span redacted: the
// copy is headed for an issue or a chat, and a token the model echoed in
// a command line should not travel with it.
func (m *model) copyConversation() {
	var msgs []llm.Message
	if m.opts.Agent != nil {
		msgs = m.opts.Agent.MessagesSnapshot()
	}
	md, prompts := conversationMarkdown(msgs, m.opts.Cwd)
	if prompts == 0 {
		m.transcript.errorf("no conversation to copy yet")
		return
	}
	md, redacted := secret.Redact(md)
	what := fmt.Sprintf("the conversation (%s, %s)", plural(prompts, "prompt"), plural(strings.Count(md, "\n"), "line"))
	if redacted > 0 {
		what += fmt.Sprintf(", %s redacted", plural(redacted, "secret"))
	}
	m.copyOut(md, what)
}

// conversationMarkdown is the conversation as a reader would want it
// pasted into an issue or a note: what the user typed, what the model
// answered, and one line per tool call saying what it did. Tool output and
// thinking stay out, as they would bury the exchange, and so does
// everything the harness wrote into the user's turn (attached skills and
// memory, the repository map, hook context, undo and goal notes), which
// the user never typed. prompts counts the user's own messages.
func conversationMarkdown(msgs []llm.Message, cwd string) (md string, prompts int) {
	var sb strings.Builder
	last := llm.Role("")
	section := func(r llm.Role) {
		if r == last {
			return
		}
		last = r
		if r == llm.RoleUser {
			sb.WriteString("## User\n\n")
		} else {
			sb.WriteString("## Assistant\n\n")
		}
	}
	for _, msg := range msgs {
		typed := false
		for _, b := range msg.Blocks {
			switch {
			case b.Type == llm.BlockText && msg.Role == llm.RoleUser:
				text := strings.TrimSpace(b.Text)
				if text == "" || harnessText(b) {
					continue
				}
				section(llm.RoleUser)
				sb.WriteString(text + "\n\n")
				typed = true
			case b.Type == llm.BlockImage && msg.Role == llm.RoleUser:
				section(llm.RoleUser)
				sb.WriteString("*(image attached)*\n\n")
			case b.Type == llm.BlockText:
				if text := strings.TrimSpace(b.Text); text != "" {
					section(llm.RoleAssistant)
					sb.WriteString(text + "\n\n")
				}
			case b.Type == llm.BlockToolUse:
				section(llm.RoleAssistant)
				line := "- " + b.Name
				if sum := present.ToolSummary(b.Name, string(b.Input), 100, cwd); sum != "" {
					line += ": " + sum
				}
				sb.WriteString(line + "\n\n")
			}
		}
		if typed {
			prompts++
		}
	}
	if prompts == 0 {
		return "", 0
	}
	return strings.TrimRight(sb.String(), "\n") + "\n", prompts
}

// harnessText reports a user-role text block the harness wrote rather
// than the user: the ones marked so, the notes it writes on the user's
// behalf, and the attachments the hook and skill paths (and older
// sessions) leave unmarked.
func harnessText(b llm.Block) bool {
	text := strings.TrimSpace(b.Text)
	if b.Synthetic || session.HarnessNote(text) {
		return true
	}
	for _, p := range []string{"[repository map:", "<hook-context>", "<skill name="} {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// copyOut puts text on the clipboard and says what was copied, in the
// status line. When no way to the clipboard worked the text is shown in
// the transcript instead, where it can at least be selected.
func (m *model) copyOut(text, what string) {
	osc, err := m.clip(text)
	switch {
	case err != nil:
		m.transcript.info("copy (clipboard unavailable): " + err.Error() + "\n" + text)
	case osc:
		m.note("sent " + what + " to the terminal's clipboard (OSC 52)")
	default:
		m.note("copied " + what)
	}
}

// clip puts text on the clipboard: the system's helper, else OSC 52,
// which reaches the local clipboard through ssh in the terminals that
// support it. osc reports that OSC 52 carried it; err is the helper's
// failure when neither could.
func (m *model) clip(text string) (osc bool, err error) {
	copyText := m.copyText
	if copyText == nil {
		copyText = writeClipboardText
	}
	if err = copyText(text); err == nil {
		return false, nil
	}
	if osc52(text) {
		return true, nil
	}
	return false, err
}
