package tui

import (
	"fmt"
	"strings"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// exitSummary is what is printed once the alternate screen is gone:
// everything the session drew vanishes with it, so without this the
// terminal said nothing about what the run did, what it cost, or how to
// come back to it. A session that never recorded anything has nothing to
// resume and prints nothing.
func (m *model) exitSummary() string {
	sess, ag := m.opts.Session, m.opts.Agent
	if sess == nil || ag == nil || sess.EventCount() == 0 {
		return ""
	}
	resume := "resume with: janetcode --resume " + sess.Meta.ID
	st := ag.Stats()
	if st.Turns == 0 {
		return "session " + sess.Label() + " · nothing new this run\n" + resume + "\n"
	}
	parts := []string{"session " + sess.Label(), textfmt.Plural(st.Turns, "turn")}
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
	return strings.Join(parts, " · ") + "\n" + resume + "\n"
}
