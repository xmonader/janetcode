package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func altZ(h *harness) {
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}, Alt: true})
}

func TestStashStacksAndPops(t *testing.T) {
	h := newHarness(t)
	h.keys("first draft")
	altZ(h)
	h.keys("second draft")
	altZ(h)
	if v := h.m.input.Value(); v != "" {
		t.Fatalf("stashing left %q", v)
	}
	altZ(h)
	if v := h.m.input.Value(); v != "second draft" {
		t.Fatalf("pop = %q", v)
	}
	if h.m.status != "1 still stashed" {
		t.Fatalf("status after a pop: %q", h.m.status)
	}
	// A box with text stashes it rather than popping over it.
	altZ(h)
	if v := h.m.input.Value(); v != "" || len(h.m.stash) != 2 {
		t.Fatalf("value %q, stash %v", v, h.m.stash)
	}
	altZ(h)
	h.m.input.Reset()
	altZ(h)
	if len(h.m.stash) != 0 || h.m.status != "" {
		t.Fatalf("the last pop left %v and says %q", h.m.stash, h.m.status)
	}
	// Nothing reaches the prompt history, in memory or on disk.
	for _, e := range h.m.hist.entries {
		if strings.Contains(e.Text, "draft") {
			t.Fatalf("a stashed draft is in the history: %v", e)
		}
	}
}

func TestStashCommandChoosesAndDrops(t *testing.T) {
	h := newHarness(t)
	for _, s := range []string{"alpha", "beta", "gamma"} {
		h.keys(s)
		altZ(h)
	}
	h.keys("/stash")
	h.enter()
	if h.m.picker == nil {
		t.Fatal("/stash opened nothing")
	}
	// Newest first: drop gamma, then take alpha, the last row.
	h.update(tea.KeyMsg{Type: tea.KeyCtrlD})
	h.keys("y")
	if got := strings.Join(h.m.stash, ","); got != "alpha,beta" {
		t.Fatalf("after drop: %s", got)
	}
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	h.enter()
	if v := h.m.input.Value(); v != "alpha" || strings.Join(h.m.stash, ",") != "beta" {
		t.Fatalf("value %q, stash %v", v, h.m.stash)
	}
}
