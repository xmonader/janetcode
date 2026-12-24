package aiwatch

import (
	"fmt"
	"strings"
)

// Message is the instruction the comments of a poll become. It names
// each file and line and quotes the comment, so the user sees exactly
// what was sent on their behalf.
func Message(r Result) string {
	var sb strings.Builder
	sb.WriteString("AI comments saved in the project's files (--watch-ai):\n")
	do, ask := false, false
	quote := func(c Comment) {
		kind := "context"
		switch c.Mark {
		case '!':
			kind, do = "AI!", true
		case '?':
			kind, ask = "AI?", true
		}
		fmt.Fprintf(&sb, "\n%s:%d (%s)\n", c.Path, c.Line, kind)
		for _, l := range c.Text {
			sb.WriteString("    " + l + "\n")
		}
	}
	for _, c := range r.Requests {
		quote(c)
	}
	for _, c := range r.Context {
		quote(c)
	}
	if do {
		sb.WriteString("\nDo what each AI! comment asks, reading the code around it. When it is done, remove that comment")
		if len(r.Context) > 0 {
			sb.WriteString(" and the context comments you used")
		}
		sb.WriteString(" from the file.")
	}
	if ask {
		sb.WriteString("\nAnswer each AI? comment. It is a question: make no edits for it, and leave the comment where it is.")
	}
	return sb.String()
}
