package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

// multiClickModel is a model with a copy sink and a transcript of two
// info lines, plus a helper to find the screen cell of a word.
func multiClickModel(t *testing.T) (m *model, copied *[]string, at func(word string) (x, y int)) {
	t.Helper()
	here := t.TempDir()
	sess := newSession(t, here)
	m = newModel(Options{Agent: &agent.Agent{Tools: tool.NewRegistry(), Model: "m", Log: sess, Root: here}, Session: sess, Provider: "fake", Cwd: here, Version: "test"})
	copied = new([]string)
	m.copyText = func(s string) error { *copied = append(*copied, s); return nil }
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	m.transcript.info("alpha bravo charlie\ndelta echo foxtrot")
	m.refresh(false)
	at = func(word string) (int, int) {
		top := 1 + m.planHeight()
		for i := 0; i < m.viewport.Height; i++ {
			if l := m.viewport.YOffset + i; l < len(m.viewport.lines) {
				line := ansi.Strip(m.viewport.lines[l])
				if x := strings.Index(line, word); x >= 0 {
					return ansi.StringWidth(line[:x]) + 1, top + i
				}
			}
		}
		t.Fatalf("%q not on screen", word)
		return 0, 0
	}
	return m, copied, at
}

func mclick(m *model, x, y int) {
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
}

func TestDoubleClickSelectsWordTripleSelectsLine(t *testing.T) {
	m, copied, at := multiClickModel(t)
	x, y := at("bravo")
	mclick(m, x, y)
	if len(*copied) != 0 {
		t.Fatalf("a single click copied %q", *copied)
	}
	mclick(m, x, y)
	if len(*copied) != 1 || (*copied)[0] != "bravo" {
		t.Fatalf("double click copied %q", *copied)
	}
	mclick(m, x, y)
	if len(*copied) != 2 || (*copied)[1] != "alpha bravo charlie" {
		t.Fatalf("triple click copied %q", *copied)
	}
	mclick(m, x, y) // a fourth press starts over as a single click
	if len(*copied) != 2 || m.viewport.sel.on {
		t.Fatalf("fourth click: copied=%q sel=%v", *copied, m.viewport.sel.on)
	}
}

func TestDoubleClickNeedsSameCellAndTime(t *testing.T) {
	m, copied, at := multiClickModel(t)
	now := time.Now()
	clickNow = func() time.Time { return now }
	t.Cleanup(func() { clickNow = time.Now })
	x, y := at("bravo")
	mclick(m, x, y)
	now = now.Add(2 * doubleClickGap)
	mclick(m, x, y)
	if len(*copied) != 0 {
		t.Fatalf("slow second click copied %q", *copied)
	}
	now = now.Add(time.Millisecond)
	mclick(m, x+2, y) // another cell in the same word
	if len(*copied) != 0 {
		t.Fatalf("second click elsewhere copied %q", *copied)
	}
}

func TestDoubleClickOnBlankSelectsNothing(t *testing.T) {
	m, copied, at := multiClickModel(t)
	_, y := at("alpha")
	mclick(m, 70, y)
	mclick(m, 70, y)
	if len(*copied) != 0 || m.viewport.sel.on {
		t.Fatalf("blank double click: copied=%q sel=%v", *copied, m.viewport.sel.on)
	}
}

// A double click on a foldable entry selects its text and leaves the
// entry as it was: the first click's fold is put back.
func TestDoubleClickDoesNotLeaveEntryFolded(t *testing.T) {
	m, copied, at := multiClickModel(t)
	e := &entry{kind: entryTool, call: agent.ToolCall{ID: "t9", Name: "bash"}, output: "line one\nline two\nline three\n", done: true}
	m.transcript.add(e)
	m.refresh(false)
	x, y := at("bash")
	before := e.expanded
	mclick(m, x, y)
	if e.expanded == before {
		t.Fatal("single click did not fold")
	}
	mclick(m, x, y)
	if e.expanded != before {
		t.Fatal("double click left the entry toggled")
	}
	if len(*copied) != 1 || (*copied)[0] != "bash" {
		t.Fatalf("copied %q", *copied)
	}
}

// The edge of a tool block is drawing: a copy over it gives the text the
// screen showed before there was one.
func TestCopyLeavesTheToolEdgeOut(t *testing.T) {
	m, copied, _ := multiClickModel(t)
	m.transcript.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "t9", Name: "bash"}, output: "one\ntwo\n", done: true})
	m.refresh(false)
	m.viewport.setSelection(cell{0, 0}, cell{len(m.viewport.lines) - 1, 80})
	m.copySelection()
	if got := strings.Join(*copied, ""); strings.Contains(got, edgeGlyph) || !strings.Contains(got, "✓ bash") || !strings.Contains(got, "\n  one") {
		t.Fatalf("copied %q", got)
	}
}
