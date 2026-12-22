package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestApprovalWarningSurvivesALongCommand: the warning follows the call on
// the prompt's one row, and a command long enough to fill the row pushed
// it off the end. The longest commands are the ones that need it.
func TestApprovalWarningSurvivesALongCommand(t *testing.T) {
	for _, width := range []int{80, 100, 160} {
		for _, queued := range []int{0, 2} {
			t.Run(fmt.Sprintf("%d columns %d queued", width, queued), func(t *testing.T) {
				h := newHarness(t)
				h.update(tea.WindowSizeMsg{Width: width, Height: 30})
				for range queued {
					h.m.turn.queued = append(h.m.turn.queued, "later")
				}
				call := bashCall("echo " + strings.Repeat("harmless ", 40) + "; rm -rf build")
				call.Warning = "recursive delete"
				putUp(h, call)
				row := plain(h.m.footerNotice())
				if !strings.Contains(row, "⚠ recursive delete") || !strings.Contains(row, "allow bash echo") {
					t.Errorf("the row lost the warning or the call: %q", row)
				}
				if queued > 0 && !strings.Contains(row, "queued 2") {
					t.Errorf("the row lost the queue: %q", row)
				}
			})
		}
	}
}
