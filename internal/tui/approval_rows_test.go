package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/agent"
)

// askWith opens an approval prompt for a call carrying the given reason.
func askWith(h *harness, why, stop string) {
	h.m.turn.running = true
	h.update(permissionMsg{ctx: context.Background(), reply: make(chan verdict, 1), call: agent.ToolCall{
		ID: "c1", Name: "write_file", Why: why, Stop: stop,
		Input: json.RawMessage(`{"path":"two.txt","content":"x"}`)}})
}

// The "to stop" half of the reason is what the user acts on. It used to be
// clipped off at 80 to 100 columns; now it wraps onto a second row, and the
// reserved footer grows with it so the input box is not covered.
func TestApprovalWhyKeepsToStopAdvice(t *testing.T) {
	why := "permission mode Ask: edits and commands ask"
	stop := "choose Always allow to save the rule, or switch mode (/edits, /auto, /yolo)"
	for _, width := range []int{80, 100} {
		h := newHarness(t)
		h.update(tea.WindowSizeMsg{Width: width, Height: 30})
		askWith(h, why, stop)
		view := flat(h.m.View())
		if !strings.Contains(view, "to stop: choose Always allow to save the rule, or switch mode (/edits, /auto, /yolo)") {
			t.Errorf("%d cols: the to-stop advice is clipped:\n%s", width, view)
		}
		if got := len(h.m.permissionWhyRows()); got != 2 {
			t.Errorf("%d cols: %d rows, want 2", width, got)
		}
		if lines := strings.Count(plain(h.m.View()), "\n") + 1; lines != h.m.height {
			t.Errorf("%d cols: frame is %d rows, window %d", width, lines, h.m.height)
		}
	}
}

// A reason that fits stays on one row and costs one row of height.
func TestApprovalWhyShortStaysOneRow(t *testing.T) {
	h := newHarness(t)
	askWith(h, "x", "y")
	if got := h.m.permissionWhyRows(); len(got) != 1 || !strings.Contains(got[0], "Asked because x; to stop: y") {
		t.Fatalf("rows = %q", got)
	}
	h.m.pending = nil
	if got := h.m.permissionWhyRows(); got != nil {
		t.Fatalf("rows without a prompt = %q", got)
	}
}

// Text so long that two rows cannot hold it gives way at the end, and
// never wraps into a third row.
func TestApprovalWhyNeverExceedsTwoRows(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 60, Height: 30})
	askWith(h, strings.Repeat("because ", 30), strings.Repeat("stop ", 40))
	rows := h.m.permissionWhyRows()
	if len(rows) != 2 || !strings.HasSuffix(rows[1], "…") {
		t.Fatalf("rows = %q", rows)
	}
}

// Messages typed while a prompt is open are still queued; the count stays
// on the notice row instead of vanishing until the prompt closes.
func TestQueuedCountSurvivesApprovalPrompt(t *testing.T) {
	h := newHarness(t)
	h.m.turn.queued = []string{"next thing"}
	askWith(h, "", "")
	if got := plain(h.m.footerNotice()); !strings.Contains(got, "allow write_file") || !strings.HasSuffix(got, "queued 1") {
		t.Fatalf("notice = %q", got)
	}
	h.m.turn.queued = nil
	if got := plain(h.m.footerNotice()); strings.Contains(got, "queued") {
		t.Fatalf("notice with nothing queued = %q", got)
	}
	// A long call line gives way to the count, not the other way round.
	h.m.turn.queued = []string{"a", "b"}
	h.update(tea.WindowSizeMsg{Width: 40, Height: 30})
	if got := plain(h.m.footerNotice()); !strings.HasSuffix(got, "queued 2") || len([]rune(got)) > h.m.width {
		t.Fatalf("narrow notice = %q", got)
	}
}
