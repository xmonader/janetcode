package tui

import (
	"fmt"
	"strconv"
	"strings"
)

const copyUsage = "usage: /copy [code [n] | all]"

// copyCommand is /copy: the last reply alone, "code [n]" for one of its
// code blocks (the last when n is left out), "all" for the conversation.
func (m *model) copyCommand(arg string) {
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
