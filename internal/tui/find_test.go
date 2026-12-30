package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/keymap"
)

// needles is a transcript taller than the window with two matches for
// "needle", far apart, the first in capitals.
func needles(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 80, Height: 12})
	for i := 0; i < 30; i++ {
		h.m.transcript.info(fmt.Sprintf("filler line %d", i))
	}
	h.m.transcript.info("the NEEDLE is here")
	for i := 0; i < 30; i++ {
		h.m.transcript.info(fmt.Sprintf("more %d", i))
	}
	h.m.transcript.info("second needle")
	h.m.refresh(false)
	return h
}

func (h *harness) key(t tea.KeyType) { h.update(tea.KeyMsg{Type: t}) }

func (h *harness) status() string { return plain(h.m.statusView()) }

// /find q opens the bar on the query: the match nearest the view is
// current, enter and n step forward and wrap, N and up step back, and
// the counter says which match of how many.
func TestFindBarStepsAndWraps(t *testing.T) {
	h := needles(t)
	h.keys("/find needle")
	h.enter()
	if h.m.mode() != modeFind {
		t.Fatalf("mode = %v, want find", h.m.mode())
	}
	if s := h.status(); !strings.Contains(s, "2 of 2") {
		t.Fatalf("pinned at the bottom, the match on screen should be current; status = %q", s)
	}
	h.enter()
	if s := h.status(); !strings.Contains(s, "1 of 2") || !strings.Contains(s, "wrapped") {
		t.Fatalf("enter should wrap to the first match; status = %q", s)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "the NEEDLE is here") {
		t.Fatalf("view not at the first match:\n%s", v)
	}
	h.keys("n")
	if s := h.status(); !strings.Contains(s, "2 of 2") {
		t.Fatalf("n should step forward; status = %q", s)
	}
	h.keys("N")
	if s := h.status(); !strings.Contains(s, "1 of 2") {
		t.Fatalf("N should step back; status = %q", s)
	}
	h.key(tea.KeyUp)
	if s := h.status(); !strings.Contains(s, "2 of 2") {
		t.Fatalf("up from the first should wrap to the last; status = %q", s)
	}
	h.key(tea.KeyDown)
	if s := h.status(); !strings.Contains(s, "1 of 2") {
		t.Fatalf("down should step forward; status = %q", s)
	}
	if h.m.input.Value() != "" {
		t.Fatalf("n/N reached the prompt: %q", h.m.input.Value())
	}
}

// Typing searches as you type, with smart-case: lower case matches both,
// an upper-case letter matches case exactly. Backspace widens it again.
func TestFindBarIsIncrementalAndSmartCase(t *testing.T) {
	h := needles(t)
	h.keys("/find")
	h.enter()
	if s := h.status(); !strings.Contains(s, "find: ") || strings.Contains(s, " of ") {
		t.Fatalf("an empty bar should count nothing; status = %q", s)
	}
	h.keys("need")
	if s := h.status(); !strings.Contains(s, "of 2") {
		t.Fatalf("lower case should match both; status = %q", s)
	}
	h.key(tea.KeyBackspace)
	h.key(tea.KeyBackspace)
	h.key(tea.KeyBackspace)
	h.key(tea.KeyBackspace)
	h.keys("NEED")
	if s := h.status(); !strings.Contains(s, "1 of 1") {
		t.Fatalf("an upper-case query should match case; status = %q", s)
	}
	if v := plain(h.m.View()); !strings.Contains(v, "the NEEDLE is here") {
		t.Fatalf("view should follow the only match:\n%s", v)
	}
	h.keys("zz")
	if s := h.status(); !strings.Contains(s, "no match") {
		t.Fatalf("status = %q", s)
	}
}

// esc closes the bar, takes the highlights away and puts the view back
// where it was, following new output again when it was before.
func TestFindBarEscRestores(t *testing.T) {
	h := needles(t)
	if !h.m.pinned {
		t.Fatal("setup: the view should follow the output")
	}
	h.keys("/find NEEDLE")
	h.enter()
	if h.m.pinned {
		t.Fatal("jumping to an earlier match should stop following the output")
	}
	if v := h.m.View(); !strings.Contains(v, findCurOn) {
		t.Fatal("the current match is not highlighted")
	}
	h.key(tea.KeyEsc)
	if h.m.fbar != nil || h.m.mode() != modePrompt {
		t.Fatal("esc should close the bar")
	}
	if !h.m.pinned || !strings.Contains(plain(h.m.View()), "second needle") {
		t.Fatalf("esc should return to the bottom:\n%s", plain(h.m.View()))
	}
	if v := h.m.View(); strings.Contains(v, findOn) || strings.Contains(v, findCurOn) {
		t.Fatal("highlights left behind after esc")
	}
	// A bare /find reopens the last query.
	h.keys("/find")
	h.enter()
	if s := h.status(); !strings.Contains(s, "find: NEEDLE") {
		t.Fatalf("bare /find should reuse the last query; status = %q", s)
	}
	h.key(tea.KeyEsc)

	// From a view scrolled to the top, esc goes back to the top.
	h.m.viewport.GotoTop()
	h.m.syncPinned()
	h.keys("/find second")
	h.enter()
	if h.m.viewport.YOffset == 0 {
		t.Fatal("the view did not move to the match")
	}
	h.update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if h.m.fbar != nil || h.m.viewport.YOffset != 0 {
		t.Fatalf("ctrl+c should close and restore; offset %d", h.m.viewport.YOffset)
	}
}

// The highlight goes around the matched characters only and leaves the
// line's own styling as it was: the text is unchanged, a match that
// crosses a style change stays highlighted past it, and wide or accented
// characters are counted as characters.
func TestFindPaintKeepsStyling(t *testing.T) {
	line := "\x1b[31mhello \x1b[1mwor\x1b[22mld\x1b[0m tail"
	out := findPaint(line, [][2]int{{6, 5}}, -1)
	if ansi.Strip(out) != ansi.Strip(line) {
		t.Fatalf("text changed: %q", ansi.Strip(out))
	}
	want := "\x1b[31mhello \x1b[1m" + findOn + "wor\x1b[22m" + findOn + "ld"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("got %q\nwant prefix %q", out, want)
	}
	if !strings.HasSuffix(out, findOff+" tail") {
		t.Fatalf("highlight not switched off before the rest: %q", out)
	}

	u := "\x1b[2mhé 世界 wörld\x1b[0m"
	plainU := visibleText(u)
	cols := matchCols(foldString(plainU), "wörld")
	if len(cols) != 1 || cols[0] != 6 {
		t.Fatalf("matchCols = %v, want [6]", cols)
	}
	got := findPaint(u, [][2]int{{cols[0], 5}}, cols[0])
	if !strings.Contains(got, findCurOn+"wörld") || ansi.Strip(got) != plainU {
		t.Fatalf("unicode paint = %q", got)
	}
	if findPaint("plain", nil, -1) != "plain" {
		t.Fatal("no spans should leave the line alone")
	}
}

// foldedTool is a finished tool call whose output is long enough to be
// folded, with the word only in its hidden part.
func foldedTool(word string) *entry {
	var out strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&out, "row %d\n", i)
	}
	out.WriteString("the " + word + " row\nthe end\n")
	return &entry{kind: entryTool, call: agent.ToolCall{ID: "t1", Name: "bash",
		Input: json.RawMessage(`{"command":"seq 60"}`)}, output: out.String(), done: true}
}

// Output folded out of sight is searched too: its match counts, the view
// moves to the entry, and stepping onto it unfolds the entry to show the
// match. esc folds it back.
func TestFindSearchesFoldedOutput(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 80, Height: 20})
	h.m.transcript.info("before")
	e := h.m.transcript.add(foldedTool("zebra"))
	h.m.transcript.info("after")
	h.m.refresh(false)
	if strings.Contains(h.m.lastContent, "zebra") {
		t.Fatal("setup: the word should be folded away")
	}
	h.keys("/find zebra")
	h.enter()
	if s := h.status(); !strings.Contains(s, "1 of 1") || !strings.Contains(s, "folded") {
		t.Fatalf("folded match not counted; status = %q", s)
	}
	if e.expanded {
		t.Fatal("typing should not unfold anything")
	}
	h.enter()
	if !e.expanded {
		t.Fatal("stepping onto the folded match should unfold it")
	}
	if !strings.Contains(plain(h.m.View()), "the zebra row") {
		t.Fatalf("unfolded match not in view:\n%s", plain(h.m.View()))
	}
	if s := h.status(); !strings.Contains(s, "1 of 1") {
		t.Fatalf("after unfolding, the drawn match should replace the folded one; status = %q", s)
	}
	h.key(tea.KeyEsc)
	if e.expanded || strings.Contains(h.m.lastContent, "zebra") {
		t.Fatal("esc should fold back what the search unfolded")
	}
}

// The bar lives in the status line, which keeps to the window's width
// however long the query.
func TestFindBarFitsNarrowWindow(t *testing.T) {
	h := needles(t)
	h.update(tea.WindowSizeMsg{Width: 40, Height: 12})
	h.keys("/find " + strings.Repeat("needle ", 10))
	h.enter()
	for i, l := range strings.Split(h.m.View(), "\n") {
		if w := ansi.StringWidth(l); w > 40 {
			t.Fatalf("line %d is %d wide: %q", i, w, plain(l))
		}
	}
}

// ctrl+f opens the bar on an empty prompt. With text in the prompt it is
// the composer's forward-a-character, as it is in readline, and it no
// longer pages the transcript: pgdown does. In the bar it goes back to
// editing the query after a step.
func TestCtrlFOpensFindOnAnEmptyPrompt(t *testing.T) {
	h := needles(t)
	h.m.viewport.GotoTop()
	h.m.syncPinned()
	h.key(tea.KeyCtrlF)
	if h.m.fbar == nil || !h.m.fbar.typing {
		t.Fatal("ctrl+f on an empty prompt should open the bar, typing")
	}
	if h.m.viewport.YOffset != 0 {
		t.Fatalf("ctrl+f paged the transcript to %d", h.m.viewport.YOffset)
	}
	h.keys("needle")
	h.enter()
	if h.m.fbar.typing {
		t.Fatal("enter should leave typing")
	}
	h.key(tea.KeyCtrlF)
	if !h.m.fbar.typing {
		t.Fatal("ctrl+f in the bar should go back to typing")
	}
	h.keys("s")
	if h.m.fbar.q != "needles" {
		t.Fatalf("query = %q", h.m.fbar.q)
	}
	h.key(tea.KeyEsc)

	h.keys("ab")
	h.key(tea.KeyLeft)
	h.key(tea.KeyLeft)
	h.key(tea.KeyCtrlF)
	if h.m.fbar != nil {
		t.Fatal("ctrl+f with text in the prompt should not open the bar")
	}
	h.keys("X")
	if got := h.m.input.Value(); got != "aXb" {
		t.Fatalf("ctrl+f should move the cursor forward; input = %q", got)
	}
}

// The find action can move to another key, which then works whatever is
// in the prompt.
func TestFindKeyRebinds(t *testing.T) {
	h := needles(t)
	km, err := keymap.Resolve(keymap.Overrides{"find": {"f3"}})
	if err != nil {
		t.Fatal(err)
	}
	h.m.keys = km
	h.keys("draft")
	h.key(tea.KeyCtrlF)
	if h.m.fbar != nil {
		t.Fatal("ctrl+f should no longer open the bar")
	}
	h.key(tea.KeyF3)
	if h.m.fbar == nil {
		t.Fatal("f3 should open the bar even with text in the prompt")
	}
	h.key(tea.KeyEsc)
	if h.m.input.Value() != "draft" {
		t.Fatalf("the bar should leave the prompt alone; input = %q", h.m.input.Value())
	}
	if !strings.Contains(h.m.helpText(), "f3 or /find finds text") {
		t.Fatalf("/help all does not name the bound key:\n%s", h.m.helpText())
	}
}

// An output whose matches are only split across wrapped rows draws the
// same once unfolded. N used to stay on its folded match for ever,
// unfolding it again on every press.
func TestFindStepsPastAnOutputThatUnfoldsTheSame(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 80, Height: 20})
	e := h.m.transcript.add(&entry{kind: entryTool, call: agent.ToolCall{ID: "t1", Name: "bash",
		Input: json.RawMessage(`{"command":"echo"}`)}, output: strings.Repeat("zebra", 40) + "\n", done: true})
	h.m.refresh(false)
	h.keys("/find zebra")
	h.enter()
	h.enter()
	first := h.status()
	for i := 0; i < 3; i++ {
		h.keys("N")
	}
	if s := h.status(); s == first || strings.Contains(s, "unfolded") {
		t.Fatalf("N did not move: before %q, after %q", first, s)
	}
	for _, hit := range h.m.fbar.hits {
		if hit.e != nil {
			t.Fatal("a folded hit is left for an entry already unfolded")
		}
	}
	if len(h.m.fbar.opened) != 1 || h.m.fbar.opened[0] != e {
		t.Fatalf("opened = %d entries, want the one", len(h.m.fbar.opened))
	}
}

// A match in a tool's header line does not hide one in its folded output.
func TestFindCountsFoldedMatchWhenTheHeaderMatches(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 80, Height: 20})
	e := foldedTool("main.go")
	e.call.Input = json.RawMessage(`{"command":"cat main.go"}`)
	h.m.transcript.add(e)
	h.m.refresh(false)
	h.keys("/find main.go")
	h.enter()
	if s := h.status(); !strings.Contains(s, "of 2") {
		t.Fatalf("want the header and the folded match; status = %q", s)
	}
}

// Switching the current match off puts back the line's own bold.
func TestFindPaintKeepsBoldAfterTheCurrentMatch(t *testing.T) {
	got := findPaint("\x1b[1mHello world\x1b[0m", [][2]int{{0, 5}}, 0)
	want := "\x1b[1m" + findCurOn + "Hello" + findCurOff + "\x1b[1m world\x1b[0m"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
