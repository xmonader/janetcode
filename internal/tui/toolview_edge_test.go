package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/textfmt"
)

// A tool line ends with the time and, in words, how the call went.
func TestToolLineSaysFailedAndDenied(t *testing.T) {
	tr := newTranscriptStyled("dark", defaultStyles())
	tr.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "a", Name: "bash"}, done: true, isError: true, dur: "exit 1 · 2s"})
	tr.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "b", Name: "write_file"}, done: true, isError: true, denied: true})
	lines := strings.Split(plain(tr.render(renderOpts{width: 60})), "\n")
	for i, want := range map[int]string{0: "failed · exit 1 · 2s", 1: "denied"} {
		if !strings.HasSuffix(lines[i], want) || lipgloss.Width(lines[i]) != 59 {
			t.Errorf("line %d = %q, want it to end %q", i, lines[i], want)
		}
	}
}

// Calls that only looked at something are one row each, in a list; one that
// ran or failed keeps the end of what it printed.
func TestReadsAreOneRowEach(t *testing.T) {
	tr := newTranscriptStyled("dark", defaultStyles())
	run := func(id, cmd, out string, failed bool) {
		c := agent.ToolCall{ID: id, Name: "bash", Input: json.RawMessage(`{"command":"` + cmd + `"}`)}
		tr.apply(agent.Event{Kind: agent.EvToolStart, Call: &c})
		tr.apply(agent.Event{Kind: agent.EvToolResult, Call: &c, Output: out, IsError: failed})
	}
	run("a", "cat a.go", "x\n}\n}\n}\n", false)
	run("b", "grep -n x a.go", "1:x\n2:x\n3:x\n", false)
	run("c", "make", strings.Repeat("cc\n", 20)+"built", false)
	run("d", "make", strings.Repeat("cc\n", 20)+"boom", true)
	run("e", "cd src && sed -n '1,40p' a.go; sed -n 7p b.go", "}\n}\n}\n", false)
	run("g", "cat big", textfmt.TruncateTo(strings.Repeat("line\n", 900), 1000), false)
	run("f", "sed -n 'w out' a.go", "1\n2\nwrote", false)
	out := plain(tr.render(renderOpts{width: 80, renderer: builtinRenderers}))
	lines := strings.Split(out, "\n")
	if !strings.Contains(lines[0], "4 lines") || !strings.Contains(lines[1], "3 lines") || strings.Contains(out, "}") {
		t.Fatalf("reads are not one row each:\n%s", out)
	}
	if !strings.Contains(out, "+ lines") {
		t.Fatalf("a shortened result is counted as if it were whole:\n%s", out)
	}
	if !strings.Contains(out, "wrote") || !strings.Contains(out, "built") || !strings.Contains(out, "boom") {
		t.Fatalf("the end of a command that ran is missing:\n%s", out)
	}
	if all := plain(tr.render(renderOpts{width: 80, verbose: true, renderer: builtinRenderers})); !strings.Contains(all, "}") {
		t.Fatalf("ctrl+o does not bring the output back:\n%s", all)
	}
}

// Steps are one list, whatever they printed; only messages stand apart.
func TestBlankLinesOnlyAroundMessages(t *testing.T) {
	tr := newTranscriptStyled("dark", defaultStyles())
	tr.user("go")
	tr.add(&entry{kind: entryThinking, text: "hm", done: true})
	for _, id := range []string{"a", "b"} {
		tr.add(&entry{kind: entryTool, call: agent.ToolCall{ID: id, Name: "bash", Input: json.RawMessage(`{"command":"make"}`)}, done: true, output: "one\ntwo"})
	}
	tr.info("a note")
	tr.add(&entry{kind: entryAssistant, text: "said", done: true})
	var got []string
	for _, l := range strings.Split(strings.TrimRight(plain(tr.render(renderOpts{width: 60})), "\n"), "\n") {
		got = append(got, strings.TrimSpace(l))
	}
	want := "❯ go||· thought: hm|✓ bash make|one|two|✓ bash make|one|two|a note||said"
	if s := strings.Join(got, "|"); s != want {
		t.Fatalf("got  %s\nwant %s", s, want)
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
