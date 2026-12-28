package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

// TestApprovalDiffLinesCanBeReadToTheirEnd: a diff line wider than the
// window was cut with "…" folded and expanded alike, and the prompt did
// not offer ctrl+o, so what stood past the edge could not be seen at all
// before allowing the write.
func TestApprovalDiffLinesCanBeReadToTheirEnd(t *testing.T) {
	long := strings.Repeat("a", 150) + ";evil()"
	for name, preview := range map[string]string{
		"added line":    "--- x.js\n+++ x.js\n@@ -0,0 +1,2 @@\n+ok\n+" + long + "\n",
		"replaced line": "--- x.js\n+++ x.js\n@@ -1,1 +1,1 @@\n-" + strings.Repeat("a", 150) + ";good()\n+" + long + "\n",
		"plain text":    "would run\n" + long + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.update(tea.WindowSizeMsg{Width: 120, Height: 30})
			call := agent.ToolCall{ID: "w1", Name: "write_file", Input: json.RawMessage(`{"path":"x.js"}`), Preview: preview}
			putUp(h, call)
			if v := plain(h.m.View()); !strings.Contains(v, "long lines are cut, ctrl+o to expand") {
				t.Fatalf("nothing says a line is cut:\n%s", v)
			}
			if h.m.diffSeenWhole(call) {
				t.Error("a diff with a cut line counts as seen whole")
			}
			h.update(tea.KeyMsg{Type: tea.KeyCtrlO})
			// The row breaks where the width falls: compare without spaces.
			if v := strings.Join(strings.Fields(strings.ReplaceAll(plain(h.m.viewport.View()), edgeGlyph, "")), ""); !strings.Contains(v, long) {
				t.Fatalf("the expanded prompt still cuts the line:\n%s", plain(h.m.View()))
			}
		})
	}
}
