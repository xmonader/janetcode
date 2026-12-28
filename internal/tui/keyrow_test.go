package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/keymap"
)

// The row above the input names the keys as they are bound, and gives way
// in a short window and to a status line of the user's own.
func TestKeyRowFollowsBindingsAndGivesWay(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 110, Height: 30})
	keys, err := keymap.Resolve(keymap.Overrides{"palette": {"f5"}, "mode_cycle": {}})
	if err != nil {
		t.Fatal(err)
	}
	h.m.keys = keys
	row := plain(h.m.footerNotice())
	if !strings.Contains(row, "enter sends") || !strings.Contains(row, "f5 all actions") || strings.Contains(row, "mode") {
		t.Fatalf("row = %q", row)
	}
	h.m.sline.lines = []string{"mine"}
	if row := h.m.footerNotice(); row != "" {
		t.Fatalf("under a custom status line the row is %q", row)
	}
	h.m.sline.lines = nil
	h.update(tea.WindowSizeMsg{Width: 60, Height: 18})
	if row := h.m.footerNotice(); row != "" {
		t.Fatalf("in a short window the row is %q", row)
	}
}
