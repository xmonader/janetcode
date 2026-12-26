package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
)

// A file deep in the tree is found by a few of its letters, and the menu
// appears when the walk ends although no key follows.
func TestMentionSearchesTheTree(t *testing.T) {
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn})
	dir := filepath.Join(h.m.opts.Cwd, "web", "src")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Button Group.tsx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var wait tea.Cmd
	for _, r := range "see @btngrp" {
		_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if h.m.indexWait && wait == nil {
			wait = cmd
		}
	}
	if wait != nil {
		h.runCmd(wait)
	}
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got, want := h.m.input.Value(), `see @"web/src/Button Group.tsx" `; got != want {
		t.Fatalf("after tab: %q, want %q", got, want)
	}
}
