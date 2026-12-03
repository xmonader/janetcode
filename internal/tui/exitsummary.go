package tui

import (
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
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
	if usd, source, _, known := ag.SessionCost(); known {
		c := llm.FormatUSD(usd)
		if source != "reported" {
			c += " est."
		}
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
	if m.opts.Agent != nil {
		m.turnsAtSwitch = m.opts.Agent.Stats().Turns
	}
}
