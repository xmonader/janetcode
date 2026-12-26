package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A draft cleared with ctrl+c comes back with ↑, paste chip and all, and
// the history follows it as before.
func TestUpBringsBackWhatCtrlCCleared(t *testing.T) {
	h := newHarness(t)
	h.m.hist.remember("older prompt")
	h.keys("look at @a.go ")
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(strings.Repeat("line\n", 20)), Paste: true})
	draft := h.m.input.Value()
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if v := h.m.input.Value(); v != "" || h.m.quitting {
		t.Fatalf("after ctrl+c: %q", v)
	}
	up := tea.KeyMsg{Type: tea.KeyUp}
	h.update(up)
	if v := h.m.input.Value(); v != draft {
		t.Fatalf("after up: %q, want %q", v, draft)
	}
	if got := h.m.inflatePastes(h.m.input.Value()); !strings.Contains(got, "line\nline\n") {
		t.Fatalf("the chip lost its text: %q", got)
	}
	// Up again (from the top row) is the history, and down returns.
	h.update(up)
	if v := h.m.input.Value(); v != "older prompt" {
		t.Fatalf("second up: %q", v)
	}
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	if v := h.m.input.Value(); v != draft {
		t.Fatalf("down: %q", v)
	}
}

func TestClearedDraftIsDroppedBySendingAndCtrlCStillQuits(t *testing.T) {
	h := newHarness(t)
	h.keys("draft")
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	h.m.hist.remember("sent since")
	h.update(tea.KeyMsg{Type: tea.KeyUp})
	if v := h.m.input.Value(); v != "sent since" {
		t.Fatalf("up = %q", v)
	}
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !h.m.quitting {
		t.Fatal("ctrl+c twice must still quit")
	}
}
