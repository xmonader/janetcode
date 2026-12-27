package tui

import (
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/session"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// exitSummary is what is printed once the alternate screen is gone:
// everything the session drew vanishes with it, so without this the
// terminal said nothing about what the run did, what it cost, or how to
// come back to it. A session that never recorded anything has nothing to
// resume and prints nothing.
func (m *model) exitSummary() string {
	sess, ag := m.opts.Session, m.opts.Agent
	if sess == nil || ag == nil {
		return ""
	}
	var earlier []string
	for _, s := range m.leftSessions {
		earlier = append(earlier, s.Meta.ID)
	}
	tail := ""
	if len(earlier) > 0 {
		tail = "earlier this run: " + strings.Join(earlier, ", ") + "\n"
	}
	if sess.EventCount() == 0 {
		if tail == "" {
			return ""
		}
		return tail + "resume one with: janetcode --resume <id>\n"
	}
	resume := "resume with: janetcode --resume " + sess.Meta.ID + "\n"
	turns := ag.Stats().Turns - m.turnsAtSwitch
	if turns <= 0 {
		return "session " + sess.Label() + " · nothing new this run\n" + tail + resume
	}
	parts := []string{"session " + sess.Label()}
	if c, ok := ag.CostLabel(); ok {
		parts = append(parts, c)
	}
	u := ag.UsageSnapshot()
	parts = append(parts, fmt.Sprintf("in %s · out %s", textfmt.Tokens(u.InputTokens+u.CacheReadTokens+u.CacheWriteTokens), textfmt.Tokens(u.OutputTokens)))
	files := map[string]bool{}
	for _, c := range ag.Changes() {
		if !c.Undone {
			files[c.Path] = true
		}
	}
	if len(files) > 0 {
		parts = append(parts, textfmt.Plural(len(files), "file")+" changed")
	}
	parts = append(parts, textfmt.Plural(turns, "turn")+" this run")
	return strings.Join(parts, " · ") + "\n" + tail + resume
}

// lastExchange is the last prompt and the reply to it, drawn as they were on
// the screen that is gone, so that the answer someone quit to act on is still
// in front of them. The tool calls between the two are left out. A turn that
// has no reply prints nothing.
func (m *model) lastExchange() string {
	t := m.transcript
	if t == nil {
		return ""
	}
	var prompt, reply *entry
	for _, e := range t.entries {
		switch {
		case e.kind == entryUser && !strings.HasPrefix(strings.TrimSpace(e.text), "/"):
			prompt, reply = e, nil
		case e.kind == entryAssistant && strings.TrimSpace(e.text) != "":
			reply = e
		}
	}
	if prompt == nil || reply == nil {
		return ""
	}
	width := m.width
	if width <= 0 {
		width = 80
	}
	o := renderOpts{width: width, noMermaid: m.opts.Agent == nil || m.opts.Agent.Off["mermaid"]}
	return t.renderEntry(prompt, width, o) + "\n\n" + strings.TrimRight(t.renderEntry(reply, width, o), "\n") + "\n\n"
}

// switchSession makes sess the current session, remembering the one it
// replaces when that one holds anything, for the exit summary.
func (m *model) switchSession(sess *session.Session) {
	if old := m.opts.Session; old != nil && old != sess && old.EventCount() > 0 {
		kept := m.leftSessions[:0]
		for _, s := range m.leftSessions {
			if s.Meta.ID != old.Meta.ID && s.Meta.ID != sess.Meta.ID {
				kept = append(kept, s)
			}
		}
		m.leftSessions = append(kept, old)
	}
	m.opts.Session = sess
	// A wait for a limit belongs to the session being left.
	m.cancelLimit()
	if m.opts.Agent != nil {
		m.turnsAtSwitch = m.opts.Agent.Stats().Turns
	}
}
