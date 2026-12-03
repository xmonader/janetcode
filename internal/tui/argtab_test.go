package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestTabCompletesACommandArgument: the /open, /diff, /resume, /model,
// /forget and /undo menus offer whole lines ("/open alpha.txt"), and tab
// appended the row to what was typed, leaving "/open /open alpha.txt".
// The menus that offer a bare word (/jobs kill) must keep working.
func TestTabCompletesACommandArgument(t *testing.T) {
	h := newHarness(t)
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, "alpha.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.keys("/open al")
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got := h.m.input.Value(); got != "/open alpha.txt " {
		t.Fatalf("tab after /open al = %q", got)
	}
	h.m.input.SetValue("")
	h.keys("/jobs ki")
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got := h.m.input.Value(); got != "/jobs kill " {
		t.Fatalf("tab after /jobs ki = %q", got)
	}
}

// /copy completes its words, and after "code" the last reply's blocks by
// number, each named by its first line.
func TestTabCompletesCopy(t *testing.T) {
	h, _ := copyHarness(t, threeBlocks)
	h.keys("/copy c")
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got := h.m.input.Value(); got != "/copy code " {
		t.Fatalf("tab after /copy c = %q", got)
	}
	rows, _ := h.m.menu()
	if len(rows) != 3 || rows[0].name != "1" || rows[1].help != "2 lines · line a" {
		t.Fatalf("rows after /copy code = %+v", rows)
	}
	h.keys("3")
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got := h.m.input.Value(); got != "/copy code 3 " {
		t.Fatalf("tab after /copy code 3 = %q", got)
	}
	h.m.input.SetValue("")
	h.keys("/copy a")
	h.update(tea.KeyMsg{Type: tea.KeyTab})
	if got := h.m.input.Value(); got != "/copy all " {
		t.Fatalf("tab after /copy a = %q", got)
	}
	if rows, _ := h.m.menu(); len(rows) != 0 {
		t.Fatalf("/copy all still offers %+v", rows)
	}
	h.m.input.SetValue("")
	h.keys("/copy code 9")
	if rows, _ := h.m.menu(); len(rows) != 0 {
		t.Fatalf("/copy code 9 offers %+v for a reply with 3 blocks", rows)
	}
}
