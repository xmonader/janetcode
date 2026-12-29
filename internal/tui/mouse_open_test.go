package tui

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/xmonader/janetcode/internal/agent"
)

// cellOf is the screen cell of the first occurrence of s in the
// transcript, failing the test when it is not in view.
func cellOf(t *testing.T, h *harness, s string) (x, y int) {
	t.Helper()
	top := 1 + h.m.planHeight()
	for i := 0; i < h.m.viewport.Height; i++ {
		l := h.m.viewport.YOffset + i
		if l >= len(h.m.viewport.lines) {
			break
		}
		text := ansi.Strip(h.m.viewport.lines[l])
		if j := strings.Index(text, s); j >= 0 {
			return ansi.StringWidth(text[:j]), top + i
		}
	}
	t.Fatalf("%q not on screen:\n%s", s, plain(h.m.View()))
	return 0, 0
}

func ctrlClickAt(h *harness, x, y int) tea.Cmd {
	mm, cmd := h.m.Update(tea.MouseMsg{X: x, Y: y, Ctrl: true, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h.m = mm.(*model)
	// The release comes without ctrl when it was let go first.
	h.update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	return cmd
}

// ctrl+click on a URL in a tool line opens it, and neither folds the
// entry under it nor starts a selection; a plain click there still folds.
func TestCtrlClickOpensURL(t *testing.T) {
	h := newHarness(t)
	var opened []string
	h.m.openBrowser = func(u string) error { opened = append(opened, u); return nil }
	call := agent.ToolCall{ID: "b", Name: "bash", Input: json.RawMessage(`{"command":"curl -s https://go.dev/dl"}`)}
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolRun, Call: &call})
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolResult, Call: &call, Output: strings.Repeat("x\n", 40)})
	h.m.refresh(false)
	e := h.m.transcript.findTool("b")
	was := e.expanded
	x, y := cellOf(t, h, "https://go.dev/dl")
	cmd := ctrlClickAt(h, x+3, y)
	if cmd == nil {
		t.Fatal("ctrl+click on a URL returned nothing to run")
	}
	h.update(cmd())
	if len(opened) != 1 || opened[0] != "https://go.dev/dl" {
		t.Fatalf("opened %q", opened)
	}
	if e.expanded != was || h.m.viewport.sel.on || h.m.drag.pressed || h.m.ctrlHeld {
		t.Fatalf("side effects: expanded %v->%v sel=%v drag=%v held=%v", was, e.expanded, h.m.viewport.sel.on, h.m.drag.pressed, h.m.ctrlHeld)
	}
	// Motion during a ctrl+click selects nothing either.
	h.update(tea.MouseMsg{X: x, Y: y, Ctrl: true, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h.update(tea.MouseMsg{X: x + 8, Y: y, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft})
	h.update(tea.MouseMsg{X: x + 8, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if h.m.viewport.sel.on || e.expanded != was {
		t.Fatalf("ctrl+drag selected or folded: sel=%v expanded=%v", h.m.viewport.sel.on, e.expanded)
	}
	// The same spot without ctrl is the ordinary click.
	h.update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	h.update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if e.expanded == was {
		t.Fatal("a plain click no longer folds the entry")
	}
}

// A browser that cannot be started says so on the status line.
func TestCtrlClickURLOpenerFails(t *testing.T) {
	h := newHarness(t)
	h.m.openBrowser = func(string) error { return errors.New("no graphical session") }
	reply(h, "docs at https://go.dev/doc now")
	x, y := cellOf(t, h, "https://go.dev/doc")
	h.update(ctrlClickAt(h, x, y)())
	if !strings.Contains(h.m.status, "could not open https://go.dev/doc: no graphical session") {
		t.Fatalf("status = %q", h.m.status)
	}
}

// ctrl+click on path:line opens an existing workspace file in $EDITOR at
// that line; a path outside the workspace, one that does not exist, a
// symlink out of it, or a plain word opens nothing.
func TestCtrlClickOpensFileInEditor(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 300, Height: 30}) // a temporary path is long on macOS
	root := h.m.opts.Cwd
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.go")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "vim")
	var ran [][]string
	h.m.runEditor = func(c *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
		ran = append(ran, c.Args)
		return func() tea.Msg { return fn(nil) }
	}
	rel, _ := filepath.Rel(root, outside)
	reply(h, "edit `sub/a.go:3` then `"+outside+":1` and `"+rel+":2` and missing.go:4 and link.go:1 and words")

	x, y := cellOf(t, h, "sub/a.go:3")
	if cmd := ctrlClickAt(h, x+2, y); cmd != nil {
		h.update(cmd())
	}
	want := []string{"vim", "+3", filepath.Join(root, "sub", "a.go")}
	if len(ran) != 1 || strings.Join(ran[0], " ") != strings.Join(want, " ") {
		t.Fatalf("ran %q, want %q", ran, want)
	}
	for _, s := range []string{outside + ":1", rel + ":2", "missing.go:4", "link.go:1", "words"} {
		x, y := cellOf(t, h, s)
		if cmd := ctrlClickAt(h, x+1, y); cmd != nil {
			t.Fatalf("ctrl+click on %q opened something", s)
		}
		if !strings.Contains(h.m.status, "nothing to open there") {
			t.Fatalf("%q: status = %q", s, h.m.status)
		}
	}
	if len(ran) != 1 {
		t.Fatalf("editor ran again: %q", ran)
	}
}

func TestEditorArgs(t *testing.T) {
	for _, c := range []struct {
		ed, line string
		want     []string
	}{
		{"vi", "7", []string{"+7", "/p/a.go"}},
		{"/usr/bin/nvim", "", []string{"/p/a.go"}},
		{"code", "7", []string{"-g", "/p/a.go:7"}},
		{"hx", "7", []string{"/p/a.go:7"}},
	} {
		if got := editorArgs(c.ed, "/p/a.go", c.line); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("editorArgs(%q, %q) = %q, want %q", c.ed, c.line, got, c.want)
		}
	}
}

func TestTokenAt(t *testing.T) {
	s := "  héllo `a/b.go:12`, x"
	for col, want := range map[int]string{0: "", 2: "héllo", 6: "héllo", 7: "", 9: "`a/b.go:12`,", 21: "x", 40: ""} {
		if got := tokenAt(s, col); got != want {
			t.Errorf("tokenAt(%d) = %q, want %q", col, got, want)
		}
	}
}
