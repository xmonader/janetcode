package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestBackspaceAwayFromAPasteChipLeavesIt: a chip at the end of the text
// was what backspace deleted wherever the cursor was, so correcting a typo
// earlier in the line threw the paste away and left the typo.
func TestBackspaceAwayFromAPasteChipLeavesIt(t *testing.T) {
	h := newHarness(t)
	body := strings.Repeat("a line of a log file\n", 40)
	h.keys("look att ")
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(body), Paste: true})
	h.m.vimMoveTo(len("look att"))
	h.update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got, want := h.m.input.Value(), "look at [paste #1 +41 lines]"; got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
}
