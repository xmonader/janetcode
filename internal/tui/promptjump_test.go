package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestJumpBetweenPrompts(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	for _, p := range []string{"first ask", "second ask", "third ask"} {
		h.m.transcript.user(p)
		h.m.transcript.info(strings.Repeat("output\n", 60))
	}
	h.m.refresh(false)
	up := tea.KeyMsg{Type: tea.KeyUp, Alt: true}
	down := tea.KeyMsg{Type: tea.KeyDown, Alt: true}
	top := func() string {
		return plain(h.m.viewport.lines[h.m.viewport.YOffset])
	}
	for _, want := range []string{"third ask", "second ask", "first ask", "first ask"} {
		h.update(up)
		if got := top(); !strings.Contains(got, want) {
			t.Fatalf("top line = %q, want %q", got, want)
		}
	}
	if h.m.pinned {
		t.Fatal("still following the output")
	}
	for _, want := range []string{"second ask", "third ask"} {
		h.update(down)
		if got := top(); !strings.Contains(got, want) {
			t.Fatalf("top line = %q, want %q", got, want)
		}
	}
	h.update(down)
	if !h.m.pinned || !h.m.viewport.AtBottom() {
		t.Fatal("past the last prompt the view does not follow the output again")
	}
}
