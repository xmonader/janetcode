package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
)

// queueHeld starts a turn that stays open until the returned channel is
// closed, with three messages queued behind it and /queue open.
func queueHeld(t *testing.T) (*harness, chan struct{}) {
	t.Helper()
	block := make(chan struct{})
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	h := newHarness(t, ok, ok, ok, ok)
	h.m.opts.Agent.Provider = &heldOpen{until: block, inner: h.m.opts.Agent.Provider}
	for _, s := range []string{"go", "one", "two", "!three"} {
		h.keys(s)
		h.enter()
	}
	h.keys("/queue")
	h.enter()
	if h.m.ov.kind != overlayQueue {
		t.Fatalf("/queue did not open during a turn: %q\n%s", h.m.ov.kind, plain(h.m.View()))
	}
	return h, block
}

func (h *harness) rune(r rune) {
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
}

func (h *harness) wantQueue(want ...string) {
	h.t.Helper()
	if !slices.Equal(h.m.turn.queued, want) {
		h.t.Fatalf("queued = %q, want %q", h.m.turn.queued, want)
	}
}

func TestQueueListReordersDeletesAndEdits(t *testing.T) {
	h, block := queueHeld(t)
	view := plain(h.m.View())
	for _, want := range []string{"one", "two", "shell", "!three"} {
		if !strings.Contains(view, want) {
			t.Fatalf("list misses %q:\n%s", want, view)
		}
	}
	h.rune('J')
	h.wantQueue("two", "one", "!three")
	h.update(tea.KeyMsg{Type: tea.KeyShiftUp})
	h.wantQueue("one", "two", "!three")
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	h.rune('d')
	h.wantQueue("one", "!three")
	// A draft in the composer survives an edit.
	h.m.input.SetValue("half typed")
	h.update(tea.KeyMsg{Type: tea.KeyUp})
	h.enter()
	h.wantQueue("!three")
	if got := h.m.input.Value(); got != "one\n\nhalf typed" || h.m.ov.kind != "" {
		t.Fatalf("composer = %q, overlay %q", got, h.m.ov.kind)
	}
	close(block)
	h.pump(func() bool { return !h.m.turn.running && len(h.m.turn.queued) == 0 })
}

func TestQueueListSendsNow(t *testing.T) {
	h, block := queueHeld(t)
	h.update(tea.KeyMsg{Type: tea.KeyUp}) // wraps to the shell line
	h.rune('s')
	h.wantQueue("one", "two", "!three")
	if view := plain(h.m.View()); !strings.Contains(view, "cannot be sent") {
		t.Fatalf("no reason given:\n%s", view)
	}
	h.update(tea.KeyMsg{Type: tea.KeyUp})
	h.rune('s')
	h.wantQueue("one", "!three")
	if !slices.Equal(h.m.turn.steering, []string{"two"}) {
		t.Fatalf("steering = %q", h.m.turn.steering)
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.ov.kind != "" || !h.m.turn.running || h.m.turn.cancelling {
		t.Fatal("esc did more than close the list")
	}
	close(block)
	h.pump(func() bool { return !h.m.turn.running && len(h.m.turn.queued) == 0 })
}

// The turn ending while the list is open sends the first entry; the
// highlight stays on the one it was on.
func TestQueueListFollowsASentEntry(t *testing.T) {
	h := newHarness(t)
	h.m.turn.running = true
	h.m.turn.queued = []string{"one", "two", "three"}
	h.m.command("/queue")
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	if next, _ := h.m.turn.dequeue(); next != "one" {
		t.Fatalf("dequeued %q", next)
	}
	h.rune('d')
	h.wantQueue("three")
	h.m.turn.queued = nil
	h.rune('d')
	if view := plain(h.m.View()); !strings.Contains(view, "nothing is queued") {
		t.Fatalf("view:\n%s", view)
	}
}
