package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The start block offers things to type and follows the model; a short
// window drops the examples, and the conversation leaves only where you are.
func TestStartBlockGivesWay(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.update(tea.WindowSizeMsg{Width: 110, Height: 38})
	h.m.opts.Agent.Model = "other-model"
	h.m.refresh(false)
	v := plain(h.m.viewport.View())
	for _, want := range []string{"working in", "model other-model", "run go test ./... and fix whatever fails", "/undo takes changes back"} {
		if !strings.Contains(v, want) {
			t.Errorf("start block is missing %q:\n%s", want, v)
		}
	}
	h.update(tea.WindowSizeMsg{Width: 60, Height: 18})
	if v := plain(h.m.viewport.View()); strings.Contains(v, "Try typing") || !strings.Contains(v, "/undo takes") {
		t.Errorf("short window:\n%s", v)
	}
	h.m.transcript.user("hello")
	h.m.refresh(false)
	if v := plain(h.m.viewport.View()); strings.Contains(v, "/undo takes") || !strings.Contains(v, "working in") {
		t.Errorf("after the first prompt:\n%s", v)
	}
}
