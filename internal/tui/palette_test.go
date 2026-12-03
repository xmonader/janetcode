package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/keymap"
)

var altP = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}, Alt: true}

// choosePaletteRow filters the open palette to a row's name and moves
// the highlight onto it, so a test presses enter on exactly that row.
func choosePaletteRow(t *testing.T, h *harness, name string) {
	t.Helper()
	h.keys(strings.TrimPrefix(name, "/"))
	rows, _ := h.m.pickerRows()
	for i, r := range rows {
		if r.cells[0] == name {
			h.m.picker.idx = i
			return
		}
	}
	t.Fatalf("no row %q after typing it; the palette shows:\n%s", name, plain(h.m.View()))
}

func TestPaletteOpensListsKeysAndCommandsWithBindings(t *testing.T) {
	h := harnessWithKeys(t, `{"effort": "f2"}`, false)
	h.update(altP)
	if h.m.mode() != modePicker {
		t.Fatalf("alt+p did not open the palette, mode %v", h.m.mode())
	}
	rows, _ := h.m.pickerRows()
	byName := map[string]row{}
	for _, r := range rows {
		byName[r.cells[0]] = r
	}
	// The binding shown is the one in force, not the default.
	if r := byName["effort"]; r.cells[1] != "f2" {
		t.Errorf("effort row shows %q, want the rebound f2", r.cells[1])
	}
	if r := byName["history_search"]; r.cells[1] != "ctrl+r" {
		t.Errorf("history_search row shows %q", r.cells[1])
	}
	for _, d := range keymap.Defs {
		if d.Action == keymap.Palette || paletteSkips[d.Action] {
			continue
		}
		if _, ok := byName[string(d.Action)]; !ok {
			t.Errorf("key action %s is not in the palette", d.Action)
		}
	}
	for _, c := range h.m.allCommands() {
		if _, ok := byName[c.name]; !ok {
			t.Errorf("slash command %s is not in the palette", c.name)
		}
	}
	if !strings.Contains(plain(h.m.View()), "Command palette") {
		t.Errorf("palette not drawn:\n%s", plain(h.m.View()))
	}
}

func TestPaletteFilterIsFuzzyAndNothingMatchesRunsNothing(t *testing.T) {
	h := newHarness(t)
	h.update(altP)
	h.keys("rsm")
	rows, _ := h.m.pickerRows()
	found := false
	for _, r := range rows {
		found = found || r.cells[0] == "/resume"
	}
	if !found {
		t.Fatalf("\"rsm\" did not find /resume among %d rows", len(rows))
	}
	h.m.picker.field.SetValue("zzqxj")
	h.enter()
	if h.m.picker == nil {
		t.Fatal("enter with no match closed the palette")
	}
	if !strings.Contains(plain(h.m.View()), "nothing matches") {
		t.Errorf("empty result not shown:\n%s", plain(h.m.View()))
	}
}

func TestPaletteEscapeClosesAndKeepsTheDraft(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Agent.Effort = "xhigh"
	h.keys("half a thought")
	h.update(altP)
	h.keys("effort")
	h.update(esc)
	if h.m.picker != nil || h.m.mode() != modePrompt {
		t.Fatal("esc did not close the palette")
	}
	if got := h.m.input.Value(); got != "half a thought" {
		t.Fatalf("draft changed: %q", got)
	}
	if got := h.m.opts.Agent.Settings().Effort; got != "xhigh" {
		t.Fatalf("esc ran the row: effort %q", got)
	}
}

func TestPaletteEnterRunsAKeyAction(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Agent.Effort = "xhigh"
	h.keys("keep this draft")
	h.update(altP)
	choosePaletteRow(t, h, "effort")
	h.enter()
	if h.m.picker != nil {
		t.Fatal("palette still open after enter")
	}
	if got := h.m.opts.Agent.Settings().Effort; got != "max" {
		t.Fatalf("effort row did not cycle effort like alt+e: %q", got)
	}
	if got := h.m.input.Value(); got != "keep this draft" {
		t.Fatalf("running an action ate the draft: %q", got)
	}
}

func TestPaletteEnterRunsAnUnboundAction(t *testing.T) {
	// An action with no key (the user unbound it) is still reachable.
	h := harnessWithKeys(t, `{"effort": ""}`, false)
	h.m.opts.Agent.Effort = "xhigh"
	h.update(altP)
	choosePaletteRow(t, h, "effort")
	h.enter()
	if got := h.m.opts.Agent.Settings().Effort; got != "max" {
		t.Fatalf("unbound effort did not run from the palette: %q", got)
	}
}

func TestPaletteEnterRunsASlashCommand(t *testing.T) {
	h := newHarness(t)
	h.keys("draft")
	h.update(altP)
	choosePaletteRow(t, h, "/readonly")
	h.enter()
	if !h.m.opts.Agent.Settings().ReadOnly {
		t.Fatal("/readonly from the palette did not turn read-only on")
	}
	if got := h.m.input.Value(); got != "draft" {
		t.Fatalf("draft changed: %q", got)
	}
}

func TestPaletteCommandNeedingAnArgumentStartsItInTheComposer(t *testing.T) {
	h := newHarness(t)
	h.update(altP)
	choosePaletteRow(t, h, "/title")
	h.enter()
	if got := h.m.input.Value(); got != "/title " {
		t.Fatalf("composer = %q, want \"/title \" left for the argument", got)
	}
	if h.m.mode() != modePrompt {
		t.Fatalf("mode %v after choosing", h.m.mode())
	}
}

func TestPaletteActionThatHasNothingToDoSaysSo(t *testing.T) {
	// ctrl+b only pages an empty prompt; with text typed the key belongs
	// to the composer, so the palette row has nothing to run.
	h := harnessWithKeys(t, `{"page_up": "ctrl+b"}`, false)
	h.keys("typed")
	h.update(altP)
	choosePaletteRow(t, h, "page_up")
	h.enter()
	if !strings.Contains(h.m.status, "page_up has nothing to do") {
		t.Fatalf("status = %q", h.m.status)
	}
}

func TestPaletteKeyCanBeRebound(t *testing.T) {
	h := harnessWithKeys(t, `{"palette": "f3"}`, false)
	h.update(altP)
	if h.m.picker != nil {
		t.Fatal("alt+p still opens the palette after it was moved")
	}
	h.update(tea.KeyMsg{Type: tea.KeyF3})
	if h.m.picker == nil {
		t.Fatal("f3 does not open the palette")
	}
}

func TestPaletteDoesNotTakeCtrlK(t *testing.T) {
	// ctrl+k is the composer's kill-to-end-of-line; the palette must not
	// steal it.
	h := newHarness(t)
	h.keys("abc")
	h.update(tea.KeyMsg{Type: tea.KeyCtrlA})
	h.update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if h.m.picker != nil || h.m.input.Value() != "" {
		t.Fatalf("ctrl+k: picker=%v input=%q", h.m.picker != nil, h.m.input.Value())
	}
}

func TestPaletteDrawsInNarrowWindows(t *testing.T) {
	for _, w := range []int{1, 8, 16, 24, 40} {
		h := newHarness(t)
		h.update(tea.WindowSizeMsg{Width: w, Height: 14})
		h.update(altP)
		h.keys("e")
		view := h.m.View()
		for i, l := range strings.Split(plain(view), "\n") {
			if lw := lipgloss.Width(l); lw > max(w, pickerMinWidth) {
				t.Errorf("width %d: line %d is %d wide: %q", w, i, lw, l)
			}
		}
	}
}

// The keys that act on the composer's draft are not offered: run from the
// palette, "submit" sent the draft the palette says it leaves alone.
func TestPaletteLeavesOutTheDraftKeys(t *testing.T) {
	h := newHarness(t)
	h.keys("half a thought")
	h.update(altP)
	rows, _ := h.m.pickerRows()
	for _, r := range rows {
		if a := keymap.Action(r.cells[0]); paletteSkips[a] {
			t.Fatalf("the palette offers %q", a)
		}
	}
	if h.m.turn.running || h.m.input.Value() != "half a thought" {
		t.Fatal("opening the palette touched the draft")
	}
}

// A command named by the query comes before rows that only mention it:
// "copy" listed /resume and /fork, whose descriptions say copy, first.
func TestPaletteRanksTheNamedCommandFirst(t *testing.T) {
	h := newHarness(t)
	h.update(altP)
	h.keys("copy")
	rows, _ := h.m.pickerRows()
	for _, r := range rows {
		if r.section != "Commands" {
			continue
		}
		if r.cells[0] != "/copy" {
			t.Fatalf("first command for \"copy\" is %q", r.cells[0])
		}
		return
	}
	t.Fatal("no command matched \"copy\"")
}
