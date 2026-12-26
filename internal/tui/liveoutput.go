package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/tool"
)

// The last lines of a running command, under its tool line until the
// result takes their place (see tool.WithLive).

func (e *entry) setLive(text string) {
	e.live = strings.Split(text, "\n")
	e.liveRows = max(e.liveRows, len(e.live))
	e.liveSeq++
}

// liveBlock is the rows drawn for e's live output: fewer in a short window,
// and blank ones filling up to the most it has had.
func liveBlock(e *entry, width int, o renderOpts) []string {
	room := min(max(o.lines(tool.LiveLines+2)-2, 1), tool.LiveLines)
	rows := make([]string, min(e.liveRows, room))
	lines := e.live[max(0, len(e.live)-len(rows)):]
	for i := range rows {
		rows[i] = "  "
		if i < len(lines) {
			rows[i] += ansi.Truncate(strings.ReplaceAll(lines[i], "\t", "    "), max(width-4, 10), "…")
		}
	}
	return rows
}
