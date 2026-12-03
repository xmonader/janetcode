package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
	"github.com/xmonader/janetcode/internal/tool"
)

// onScreen is the screen cell where s is drawn in the frame the terminal
// gets, found by the text the user sees.
func onScreen(t *testing.T, h *harness, s string) (x, y int) {
	t.Helper()
	for i, l := range strings.Split(ansi.Strip(h.m.View()), "\n") {
		if j := strings.Index(l, s); j >= 0 {
			return ansi.StringWidth(l[:j]), i
		}
	}
	t.Fatalf("%q not on screen:\n%s", s, ansi.Strip(h.m.View()))
	return 0, 0
}

// click is a press and release at a cell, returning what the press asked
// to run.
func click(h *harness, x, y int) tea.Cmd {
	mm, cmd := h.m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h.m = mm.(*model)
	h.update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	return cmd
}

func askPermission(h *harness) chan verdict {
	reply := make(chan verdict, 1)
	h.m.turn.running = true
	h.update(permissionMsg{ctx: context.Background(), reply: reply, call: agent.ToolCall{ID: "c1", Name: "bash",
		Input: json.RawMessage(`{"command":"make all"}`)}})
	return reply
}

// A click on an approval prompt's key answers it as the key would, but
// not in the moment the prompt appears, and not on the gap between two
// keys.
func TestClickAnswersApproval(t *testing.T) {
	h := newHarness(t)
	reply := askPermission(h)
	x, y := onScreen(t, h, "always for bash")
	click(h, x+3, y)
	if h.m.pending == nil || !strings.Contains(h.m.status, "just appeared") {
		t.Fatalf("a click as the prompt appeared answered it (status %q)", h.m.status)
	}
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	gx, gy := onScreen(t, h, "allow once")
	click(h, gx+len("allow once")+1, gy) // in the spaces before "a"
	if h.m.pending == nil {
		t.Fatal("a click between two keys answered the prompt")
	}
	click(h, x+3, y)
	select {
	case v := <-reply:
		if v.d != agent.AllowSession {
			t.Fatalf("answered %v, want allow for the session", v.d)
		}
	default:
		t.Fatal("the click did not answer the prompt")
	}

	// n asks why, as the key does.
	askPermission(h)
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	x, y = onScreen(t, h, "deny (and say why)")
	click(h, x, y)
	if h.m.mode() != modeDeny {
		t.Fatalf("mode = %v after clicking n", h.m.mode())
	}
}

// A click on a row of the command menu highlights it; a click on the
// highlighted row takes it. A click on the menu's help line does nothing.
func TestClickCommandMenu(t *testing.T) {
	h := newHarness(t)
	h.keys("/")
	c, idx := h.m.menu()
	if len(c) < 2 || idx != 0 {
		t.Fatalf("menu %d rows, highlight %d", len(c), idx)
	}
	name := c[1].name
	hx, hy := onScreen(t, h, "↑↓ choose")
	click(h, hx, hy)
	if _, idx := h.m.menu(); idx != 0 || h.m.input.Value() != "/" {
		t.Fatalf("a click on the help line changed the menu: highlight %d input %q", idx, h.m.input.Value())
	}
	x, y := onScreen(t, h, name+" ")
	click(h, x, y)
	if _, idx := h.m.menu(); idx != 1 || h.m.input.Value() != "/" {
		t.Fatalf("first click: highlight %d input %q", idx, h.m.input.Value())
	}
	click(h, x, y)
	if v := h.m.input.Value(); v != "" && v != name+" " {
		t.Fatalf("second click left the input %q, want %q taken", v, name)
	}
}

// Picker rows: a click highlights, a click on the highlighted row
// chooses, a click on the title does neither.
func TestClickPickerRow(t *testing.T) {
	h := newHarness(t)
	var chosen []string
	rows := []row{
		{key: "alpha", cells: []string{"alpha", "first"}, name: "alpha"},
		{key: "bravo", cells: []string{"bravo", "second"}, name: "bravo"},
		{key: "charlie", cells: []string{"charlie", "third"}, name: "charlie"},
	}
	h.m.openPicker(&picker{title: "Pick one", rows: rows, choose: func(r row, _ string) tea.Cmd {
		chosen = append(chosen, r.name)
		return nil
	}})
	tx, ty := onScreen(t, h, "Pick one")
	click(h, tx, ty)
	x, y := onScreen(t, h, "bravo")
	click(h, x, y)
	if h.m.picker == nil || h.m.picker.idx != 1 || len(chosen) != 0 {
		t.Fatalf("first click: picker=%v chosen=%q", h.m.picker != nil, chosen)
	}
	click(h, x+8, y) // anywhere on the row
	if h.m.picker != nil || len(chosen) != 1 || chosen[0] != "bravo" {
		t.Fatalf("second click: picker open=%v chosen=%q", h.m.picker != nil, chosen)
	}
}

// A question's options: click highlights, click again picks.
func TestClickAskOption(t *testing.T) {
	h := newHarness(t)
	reply := make(chan []agent.Answer, 1)
	h.update(askMsg{ctx: context.Background(), reply: reply, questions: []agent.Question{{
		Prompt:  "Which port?",
		Options: []agent.AskOption{{Label: "8080"}, {Label: "9000"}},
	}}})
	x, y := onScreen(t, h, "2. 9000")
	click(h, x, y)
	if h.m.asking == nil || h.m.asking.opt != 1 {
		t.Fatal("the click did not highlight the option")
	}
	click(h, x, y)
	select {
	case a := <-reply:
		if len(a) != 1 || a[0].Label != "9000" {
			t.Fatalf("answers %+v", a)
		}
	default:
		t.Fatal("a click on the highlighted option did not pick it")
	}
}

// The jobs panel's rows: click highlights a job, click again opens it.
func TestClickJobsOverlayRow(t *testing.T) {
	h := newHarness(t)
	jobs := &tool.Jobs{Dir: t.TempDir()}
	h.m.opts.Jobs = jobs
	for _, c := range []string{"echo one", "echo two"} {
		if _, err := jobs.Start(h.m.opts.Cwd, c); err != nil {
			t.Fatal(err)
		}
	}
	h.m.openOverlay(overlayJobs)
	x, y := onScreen(t, h, "job 2")
	click(h, x, y)
	if h.m.ov.idx != 1 || h.m.ov.child != "" {
		t.Fatalf("first click: idx %d child %q", h.m.ov.idx, h.m.ov.child)
	}
	click(h, x, y)
	if h.m.ov.child != "2" {
		t.Fatalf("second click: child %q", h.m.ov.child)
	}
}

// Zone marks are for hit-testing only: none reaches the terminal, and a
// mark without this process's nonce is not a zone.
func TestZoneMarksStayOffScreen(t *testing.T) {
	h := newHarness(t)
	h.keys("/")
	if v := h.m.View(); strings.Contains(v, "\x1b_") {
		t.Fatalf("a zone mark reached the frame: %q", v)
	}
	if z := zoneInLine("\x1b_jcz0000:menu:1\x1b\\abc", 1); z != "" {
		t.Fatalf("a forged mark made zone %q", z)
	}
	if z := zoneInLine("ab"+zoneMark("x")+"cd"+zoneMark("")+"ef", 2); z != "x" {
		t.Fatalf("zone at 2 = %q", z)
	}
	if z := zoneInLine("ab"+zoneMark("x")+"cd"+zoneMark("")+"ef", 4); z != "" {
		t.Fatalf("an ended zone ran on: %q", z)
	}
}
