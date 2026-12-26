package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

var (
	ctrlUndo = tea.KeyMsg{Type: tea.KeyCtrlUnderscore}
	ctrlRedo = tea.KeyMsg{Type: tea.KeyCtrlY}
)

// typed sends text one key at a time, as a person types it.
func typed(h *harness, text string) {
	for _, r := range text {
		if r == ' ' {
			h.update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{r}})
			continue
		}
		h.keys(string(r))
	}
}

func wantInput(t *testing.T, h *harness, want string) {
	t.Helper()
	if got := h.m.input.Value(); got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
}

func TestPromptUndoGoesByWords(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	typed(h, "fix the bug")
	for _, want := range []string{"fix the ", "fix ", "", ""} {
		h.update(ctrlUndo)
		wantInput(t, h, want)
	}
	h.update(ctrlRedo)
	h.update(ctrlRedo)
	wantInput(t, h, "fix the ")
	typed(h, "x")
	h.update(ctrlRedo) // a new edit drops what could be redone
	wantInput(t, h, "fix the x")
}

func TestPromptUndoGroupsBurstsAndDropsTheClearedHint(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	// One key message can carry several characters.
	h.keys("fix")
	h.update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	h.keys("th")
	h.keys("is")
	h.update(ctrlUndo)
	wantInput(t, h, "fix ")
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	wantInput(t, h, "")
	h.update(ctrlUndo)
	wantInput(t, h, "fix ")
	if strings.Contains(h.m.status, "brings it back") {
		t.Fatalf("status = %q", h.m.status)
	}
}

func TestPromptUndoRestoresDeletionsPastesAndRecalls(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	typed(h, "one two")
	for range 3 {
		h.update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	h.update(ctrlUndo)
	wantInput(t, h, "one two")

	long := strings.Repeat("line\n", 20)
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(long), Paste: true})
	chipped := h.m.input.Value()
	if !strings.Contains(chipped, "[paste #1") {
		t.Fatalf("no chip: %q", chipped)
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc}) // clears
	wantInput(t, h, "")
	h.update(ctrlUndo)
	wantInput(t, h, chipped)
	if got := h.m.inflatePastes(chipped); !strings.Contains(got, long) {
		t.Fatalf("the chip lost its text: %q", got)
	}
	h.update(ctrlUndo)
	wantInput(t, h, "one two")

	h.m.hist.entries = []histEntry{{Text: "earlier"}}
	h.m.hist.idx = 1
	h.update(tea.KeyMsg{Type: tea.KeyUp})
	wantInput(t, h, "earlier")
	h.update(ctrlUndo)
	wantInput(t, h, "one two")
	h.update(tea.KeyMsg{Type: tea.KeyUp})
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	wantInput(t, h, "one two")
}

func TestPromptUndoForgetsWhatWasSent(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	typed(h, "/help")
	h.enter()
	h.update(ctrlUndo)
	wantInput(t, h, "")
}

func TestPromptUndoInVimMode(t *testing.T) {
	h := newHarnessFor(t, fakeOptions(t))
	h.m.setVim(true)
	typed(h, "alpha beta")
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.update(ctrlUndo)
	wantInput(t, h, "alpha ")
	h.update(ctrlRedo)
	wantInput(t, h, "alpha beta")
}

func TestPromptUndoSteps(t *testing.T) {
	var e promptEdits
	start := time.Unix(0, 0)
	e.record(vimSnap{"a", 1}, true, start)
	e.record(vimSnap{"ab", 2}, true, start.Add(100*time.Millisecond))
	e.record(vimSnap{"abc", 3}, true, start.Add(2*time.Second))
	if len(e.past) != 2 || e.past[1].text != "ab" {
		t.Fatalf("a pause did not end the step: %+v", e.past)
	}
	for i := range 3 * editSteps {
		e.record(vimSnap{strings.Repeat("x", i%7+2), 0}, false, start)
	}
	if len(e.past) != editSteps {
		t.Fatalf("kept %d steps", len(e.past))
	}
	big := strings.Repeat("y", editBytes)
	got := trimEdits([]vimSnap{{big, 0}, {big, 0}, {big, 0}})
	if len(got) != 1 {
		t.Fatalf("kept %d large steps", len(got))
	}
}
