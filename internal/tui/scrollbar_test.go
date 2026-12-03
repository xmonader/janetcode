package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func barModel(t *testing.T, lines int) *model {
	t.Helper()
	h := newHarness(t)
	for i := 0; i < lines; i++ {
		h.m.transcript.info(fmt.Sprintf("row %d", i))
	}
	h.m.refresh(true)
	return h.m
}

func barMouse(m *model, act tea.MouseAction, y int) {
	m.Update(tea.MouseMsg{X: m.width - 1, Y: y, Action: act, Button: tea.MouseButtonLeft})
}

// barRows is the transcript's rows of the frame, each cut to its last cell.
func barRows(m *model) []string {
	rows := strings.Split(ansi.Strip(m.viewport.View()), "\n")
	out := make([]string, len(rows))
	for i, r := range rows {
		if w := ansi.StringWidth(r); w != m.width {
			out[i] = fmt.Sprintf("<width %d>", w)
			continue
		}
		out[i] = ansi.Cut(r, m.width-1, m.width)
	}
	return out
}

func TestScrollbarOnlyWhenOverflowing(t *testing.T) {
	m := barModel(t, 2)
	if m.viewport.barOn {
		t.Fatal("scrollbar drawn for a short transcript")
	}
	for _, c := range barRows(m) {
		if c == "┃" || c == "│" {
			t.Fatalf("bar glyph on a short transcript: %v", barRows(m))
		}
	}
	for i := 0; i < 80; i++ {
		m.transcript.info(fmt.Sprintf("more %d", i))
	}
	m.refresh(false)
	if !m.viewport.barOn {
		t.Fatal("no scrollbar for an overflowing transcript")
	}
	thumbs := 0
	for _, c := range barRows(m) {
		switch c {
		case "┃":
			thumbs++
		case "│":
		default:
			t.Fatalf("a row without the bar: %v", barRows(m))
		}
	}
	if thumbs == 0 {
		t.Fatal("no thumb")
	}
	// Pinned at the bottom: the thumb is the last rows of the track.
	if rows := barRows(m); rows[len(rows)-1] != "┃" || rows[0] != "│" {
		t.Fatalf("thumb not at the bottom: %v", rows)
	}
}

// widest is the widest line of the transcript's wrapped text.
func widest(m *model) int {
	w := 0
	for _, l := range m.viewport.lines {
		w = max(w, ansi.StringWidth(l))
	}
	return w
}

// The text is wrapped to the columns left of the bar, in the same pass
// that turns the bar on: a long line is one column narrower than it is
// without the bar, and never reaches the bar's column.
func TestScrollbarNarrowsTheText(t *testing.T) {
	long := strings.Repeat("x", 300) // no break points: wraps exactly at the width
	alone := barModel(t, 0)
	alone.transcript.info(long)
	alone.refresh(false)
	if alone.viewport.barOn {
		t.Fatal("setup: bar on a short transcript")
	}
	m := barModel(t, 0)
	m.transcript.info(long)
	for i := 0; i < 80; i++ {
		m.transcript.info("filler")
	}
	m.refresh(false)
	if !m.viewport.barOn {
		t.Fatal("setup: no bar")
	}
	if got, want := widest(m), widest(alone)-1; got != want || got > m.width-1 {
		t.Fatalf("widest line %d, want %d (bar at column %d)", got, want, m.width-1)
	}
}

func TestScrollbarHiddenInPlainAndNarrow(t *testing.T) {
	m := barModel(t, 80)
	m.opts.Plain = true
	m.refresh(true)
	if m.viewport.barOn {
		t.Fatal("scrollbar in plain mode")
	}
	m.opts.Plain = false
	m.refresh(true)
	if !m.viewport.barOn {
		t.Fatal("scrollbar did not come back")
	}
	m.Update(tea.WindowSizeMsg{Width: scrollbarMinWidth - 1, Height: 30})
	if m.viewport.barOn {
		t.Fatalf("scrollbar at %d columns", m.width)
	}
}

// Shorter content takes the bar away again, and the text gets the column back.
func TestScrollbarGoesWhenContentShrinks(t *testing.T) {
	m := barModel(t, 80)
	if !m.viewport.barOn {
		t.Fatal("setup: no bar")
	}
	m.transcript.entries = m.transcript.entries[:2]
	m.refresh(true)
	if m.viewport.barOn {
		t.Fatal("bar stayed after the content fit")
	}
}

func TestScrollbarClickPagesAndDragScrolls(t *testing.T) {
	m := barModel(t, 200)
	h := m.viewport.Height
	top := 1 + m.planHeight()
	if !m.pinned || !m.viewport.AtBottom() {
		t.Fatal("setup: not at the bottom")
	}
	// Click on the track above the thumb: one page up.
	was := m.viewport.YOffset
	barMouse(m, tea.MouseActionPress, top)
	barMouse(m, tea.MouseActionRelease, top)
	if m.viewport.YOffset != was-h || m.pinned {
		t.Fatalf("page up: offset %d -> %d (page %d) pinned=%v", was, m.viewport.YOffset, h, m.pinned)
	}
	// Click below the thumb: one page down.
	barMouse(m, tea.MouseActionPress, top+h-1)
	barMouse(m, tea.MouseActionRelease, top+h-1)
	if m.viewport.YOffset != was || !m.pinned {
		t.Fatalf("page down: offset %d, want %d, pinned=%v", m.viewport.YOffset, was, m.pinned)
	}
	// Grab the thumb's last row and drag it to the top: the view goes to the top.
	barMouse(m, tea.MouseActionPress, top+h-1)
	barMouse(m, tea.MouseActionMotion, top-3) // past the edge keeps hold
	if m.viewport.YOffset != 0 {
		t.Fatalf("drag to the top: offset %d", m.viewport.YOffset)
	}
	// Half way: the view is about half way.
	_, size := m.viewport.thumb()
	barMouse(m, tea.MouseActionMotion, top+(h-size)/2+size-1)
	maxY := m.viewport.maxYOffset()
	if d := m.viewport.YOffset - maxY/2; d < -maxY/(h-size) || d > maxY/(h-size) {
		t.Fatalf("half way: offset %d of %d", m.viewport.YOffset, maxY)
	}
	barMouse(m, tea.MouseActionMotion, top+h+5)
	if !m.viewport.AtBottom() || !m.pinned {
		t.Fatalf("drag to the bottom: offset %d of %d pinned=%v", m.viewport.YOffset, maxY, m.pinned)
	}
	// After the release the pointer no longer moves the view.
	barMouse(m, tea.MouseActionMotion, top)
	barMouse(m, tea.MouseActionRelease, top)
	at := m.viewport.YOffset
	barMouse(m, tea.MouseActionMotion, top)
	if m.viewport.YOffset != at || m.barDrag.on {
		t.Fatalf("view moved after release: %d -> %d", at, m.viewport.YOffset)
	}
}

// A press on the text next to the bar still selects and folds as before.
func TestScrollbarLeavesTextClicksAlone(t *testing.T) {
	m := barModel(t, 200)
	top := 1 + m.planHeight()
	m.Update(tea.MouseMsg{X: 2, Y: top + 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.drag.pressed || m.barDrag.on {
		t.Fatalf("press on text: drag=%+v bar=%+v", m.drag, m.barDrag)
	}
}
