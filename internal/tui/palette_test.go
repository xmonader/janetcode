package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/keymap"
)

var altP = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}, Alt: true}

// choosePaletteRow filters the open palette to an action or command and
// moves the highlight onto its row, so a test presses enter on exactly it.
func choosePaletteRow(t *testing.T, h *harness, name string) {
	t.Helper()
	h.keys(strings.TrimPrefix(name, "/"))
	rows, _ := h.m.pickerRows()
	for i, r := range rows {
		if _, id, _ := strings.Cut(r.name, ":"); id == name {
			h.m.picker.idx = i
			return
		}
	}
	t.Fatalf("no row %q after typing it; the palette shows:\n%s", name, plain(h.m.View()))
}

// Nothing the palette listed before it was put in plain words is lost, and
// every row it offers runs something that exists.
func TestPaletteListsEveryKeyAndCommandOnce(t *testing.T) {
	h := harnessWithKeys(t, `{"effort": "f2"}`, false)
	h.update(altP)
	if h.m.mode() != modePicker {
		t.Fatalf("alt+p did not open the palette, mode %v", h.m.mode())
	}
	rows, _ := h.m.pickerRows()
	runs := map[string]bool{}
	for _, c := range h.m.allCommands() {
		runs[c.name] = true
	}
	offered := map[string]int{}
	for _, r := range rows {
		offered[r.name]++
		kind, id, _ := strings.Cut(r.name, ":")
		switch kind {
		case paletteKeys:
			if _, ok := actionKeys[keymap.Action(id)]; !ok {
				t.Errorf("row %q runs no action", r.cells[0])
			}
		case paletteCommands:
			if !runs[id] {
				t.Errorf("row %q runs no command %q", r.cells[0], id)
			}
		default:
			t.Errorf("row %q has no target: %q", r.cells[0], r.name)
		}
	}
	for name, n := range offered {
		if n != 1 {
			t.Errorf("%s offered %d times", name, n)
		}
	}
	for _, d := range keymap.Defs {
		if keymap.Title(d.Action) == "" {
			t.Errorf("action %s has no plain label", d.Action)
		}
		if d.Action == keymap.Palette || paletteSkips[d.Action] {
			continue
		}
		if offered["keys:"+string(d.Action)]+offered["commands:"+paletteTwins[d.Action]] != 1 {
			t.Errorf("key action %s is not in the palette exactly once", d.Action)
		}
	}
	for _, c := range h.m.allCommands() {
		n := offered["commands:"+c.name]
		for a, name := range paletteTwins {
			if name == c.name {
				n += offered["keys:"+string(a)]
			}
		}
		if n != 1 {
			t.Errorf("slash command %s is in the palette %d times", c.name, n)
		}
	}
	if !strings.Contains(plain(h.m.View()), "Command palette") {
		t.Errorf("palette not drawn:\n%s", plain(h.m.View()))
	}
}

func TestPaletteOpensOnPlainWords(t *testing.T) {
	h := harnessWithKeys(t, `{"effort": "f2"}`, false)
	h.update(tea.WindowSizeMsg{Width: 110, Height: 38})
	h.update(altP)
	v := plain(h.m.View())
	for _, want := range []string{"▸ Choose a model", "/model", "Resume a conversation", "Undo the last change", "Everything else"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in\n%s", want, v)
		}
	}
	rows, _ := h.m.pickerRows()
	for i, f := range paletteFirst {
		if rows[i].cells[0] != f.label {
			t.Errorf("row %d is %q, want %q", i, rows[i].cells[0], f.label)
		}
	}
	// The binding shown is the one in force, not the default.
	for _, r := range rows {
		if r.name == "keys:effort" && r.cells[2] != "f2 · /effort" {
			t.Errorf("effort row shows %q, want the rebound f2", r.cells[2])
		}
	}
}

// Typing finds by what a thing is for, with exact names still first.
func TestPaletteFindsByMeaning(t *testing.T) {
	h := newHarness(t)
	h.update(altP)
	for query, want := range map[string]string{
		"errors":            "commands:/lsp",
		"start over":        "commands:/clear",
		"money":             "commands:/usage",
		"mode_cycle":        "keys:mode_cycle",
		"next_favorite":     "keys:next_favorite",
		"choose a model":    "commands:/model",
		"diff":              "commands:/diff",
		"undo":              "commands:/undo",
		"change what asks":  "keys:mode_cycle",
		"search past messa": "keys:history_search",
	} {
		h.m.picker.field.SetValue(query)
		rows, _ := h.m.pickerRows()
		if len(rows) == 0 {
			t.Errorf("%q matched nothing", query)
			continue
		}
		found := rows[0].name == want
		if query == "errors" || query == "money" {
			for _, r := range rows {
				found = found || r.name == want
			}
		}
		if !found {
			t.Errorf("%q: first row %q, want %q", query, rows[0].name, want)
		}
	}
}

func TestPaletteFilterIsFuzzyAndNothingMatchesRunsNothing(t *testing.T) {
	h := newHarness(t)
	h.update(altP)
	h.keys("rsm")
	rows, _ := h.m.pickerRows()
	found := false
	for _, r := range rows {
		found = found || r.name == "commands:/resume"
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
	if !strings.Contains(h.m.status, "Scroll up: nothing to do") {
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
		if kind, a, _ := strings.Cut(r.name, ":"); kind == paletteKeys && paletteSkips[keymap.Action(a)] {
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
	if len(rows) == 0 || rows[0].name != "commands:/copy" {
		t.Fatalf("first row for \"copy\" is not /copy: %+v", rows)
	}
}
