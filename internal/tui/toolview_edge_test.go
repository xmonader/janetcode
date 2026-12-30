package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
)

// A tool line ends with the time and, in words, how the call went.
func TestToolLineSaysFailedAndDenied(t *testing.T) {
	tr := newTranscriptStyled("dark", defaultStyles())
	tr.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "a", Name: "bash"}, done: true, isError: true, dur: "exit 1 · 2s"})
	tr.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "b", Name: "write_file"}, done: true, isError: true, denied: true})
	lines := strings.Split(plain(tr.render(renderOpts{width: 60})), "\n")
	for i, want := range map[int]string{0: "failed · exit 1 · 2s", 2: "denied"} {
		if !strings.HasPrefix(lines[i], edgeGlyph) || !strings.HasSuffix(lines[i], want) || lipgloss.Width(lines[i]) != 59 {
			t.Errorf("line %d = %q, want it to end %q", i, lines[i], want)
		}
	}
}

// A note printed while the model is writing does not cut its sentence.
func TestNoteDoesNotSplitTheReply(t *testing.T) {
	tr := newTranscriptStyled("dark", defaultStyles())
	tr.apply(agent.Event{Kind: agent.EvText, Text: "the same behav"})
	tr.errorf("not now")
	tr.apply(agent.Event{Kind: agent.EvText, Text: "iour"})
	tr.finishTurn()
	if len(tr.entries) != 2 || tr.entries[0].text != "the same behaviour" || !tr.entries[0].done {
		t.Fatalf("the reply was split: %+v", tr.entries)
	}
}
