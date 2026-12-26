package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/config"
	"github.com/xmonader/janetcode/internal/i18n"
	"github.com/xmonader/janetcode/internal/prompt"
	"github.com/xmonader/janetcode/internal/slash"
)

func names(cmds []command) []string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = c.name
	}
	return out
}

func everydayNames() []string {
	var out []string
	for _, e := range slash.Everyday {
		out = append(out, e.Name)
	}
	return out
}

// A bare "/" lists the everyday commands in their order and then the
// user's own, and says how many more there are.
func TestBareSlashListsEveryday(t *testing.T) {
	h := newHarness(t)
	h.m.custom = map[string]prompt.Custom{"/aaa-mine": {Name: "aaa-mine", Help: "mine", Path: "x.md"}}
	h.keys("/")
	got := names(h.m.completions())
	want := everydayNames()
	if len(got) <= len(want) || strings.Join(got[:len(want)], " ") != strings.Join(want, " ") {
		t.Fatalf("bare / = %v", got)
	}
	builtin := map[string]bool{}
	for _, c := range commands {
		builtin[c.name] = true
	}
	mine := false
	for _, n := range got[len(want):] {
		if builtin[n] {
			t.Errorf("bare / lists the rare %s", n)
		}
		mine = mine || n == "/aaa-mine"
	}
	if !mine {
		t.Errorf("bare / lost the custom command: %v", got)
	}
	more := fmt.Sprintf("%d more: type to search, or /help all", len(commands)-len(want))
	if v := plain(h.m.View()); !strings.Contains(v, more) {
		t.Fatalf("no %q:\n%s", more, v)
	}
	// Scrolling reaches the last of them.
	for range len(want) - 1 {
		h.update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if v := plain(h.m.View()); !strings.Contains(v, "▸ /help") {
		t.Fatalf("/help not reached:\n%s", v)
	}
	h.keys("c")
	if v := plain(h.m.View()); strings.Contains(v, "more: type to search") {
		t.Fatalf("the count stayed after a letter:\n%s", v)
	}
}

// Once a letter is typed every command is searched, an everyday one ahead
// of a rare one that matches as well, and a name typed in full first.
func TestSlashSearchRanksEveryday(t *testing.T) {
	h := newHarness(t)
	for typed, want := range map[string][]string{
		"/co":  {"/commit", "/compact", "/compact-fast", "/copy", "/config", "/context", "/connect"},
		"/pr":  {"/pr", "/pr-comments"},
		"/con": {"/config", "/context", "/connect", "/context-window"},
	} {
		h.m.input.SetValue(typed)
		got := names(h.m.completions())
		if len(got) < len(want) || strings.Join(got[:len(want)], " ") != strings.Join(want, " ") {
			t.Errorf("%s = %v, want it to start %v", typed, got, want)
		}
	}
	h.m.input.SetValue("/traj")
	if got := names(h.m.completions()); len(got) == 0 || got[0] != "/trajectory" {
		t.Errorf("a rare command is not found: %v", got)
	}
}

// Every command, shown by default or not, is found by its full name,
// completes with tab and has a handler.
func TestEveryCommandTypedInFull(t *testing.T) {
	h := newHarness(t)
	h.m.opts.Config = &config.Config{} // /features reads it for its rows
	for _, c := range slash.Commands {
		if dispatch[c.Name] == nil {
			t.Errorf("%s has no handler", c.Name)
		}
		h.inputReset()
		h.keys(c.Name)
		rows, idx := h.m.menu()
		if len(rows) == 0 || rows[idx].name != c.Name {
			t.Errorf("%s typed in full highlights %v", c.Name, names(rows))
			continue
		}
		h.update(tea.KeyMsg{Type: tea.KeyTab})
		if got := h.m.input.Value(); got != c.Name+" " {
			t.Errorf("tab after %s = %q", c.Name, got)
		}
	}
}

// The menu and /help fit the screen: no line is wider than it, and at 80
// columns no everyday description is cut.
func TestEverydayFitsTheScreen(t *testing.T) {
	for _, size := range []struct{ w, h int }{{80, 24}, {44, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			h := newHarness(t)
			h.update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
			h.keys("/")
			check := func(v string) {
				t.Helper()
				lines := strings.Split(v, "\n")
				if len(lines) > size.h {
					t.Fatalf("%d lines on a %d-line screen", len(lines), size.h)
				}
				for _, l := range lines {
					if lipgloss.Width(l) > size.w {
						t.Errorf("line %d wide: %q", lipgloss.Width(l), l)
					}
				}
			}
			for i, e := range slash.Everyday {
				v := plain(h.m.View())
				check(v)
				if size.w == 80 && !strings.Contains(v, e.Short) {
					t.Errorf("row %d, %s: description cut:\n%s", i, e.Name, v)
				}
				if !strings.Contains(v, fmt.Sprintf("%d more", len(commands)-len(slash.Everyday))) {
					t.Fatalf("no count of the rest:\n%s", v)
				}
				h.update(tea.KeyMsg{Type: tea.KeyDown})
			}
			h.inputReset()
			h.m.cmdHelp("/help", []string{"/help"})
			h.m.refresh(false)
			check(plain(h.m.View()))
		})
	}
}

// /help lists the everyday commands, in order, and no others.
func TestHelpListsEveryday(t *testing.T) {
	h := newHarness(t)
	var got []string
	in := false
	for _, l := range strings.Split(h.m.briefHelpText(), "\n") {
		if l == "commands" {
			in = true
		} else if l == "" || l == "yours" {
			in = false
		} else if in {
			got = append(got, strings.Fields(l)[0])
		}
	}
	if strings.Join(got, " ") != strings.Join(everydayNames(), " ") {
		t.Fatalf("/help lists %v", got)
	}
}

// Every everyday description is in every locale: /help translates them,
// and i18n's own test only sees strings written in the call.
func TestEverydayIsTranslated(t *testing.T) {
	defer i18n.SetLanguage("en")
	known := map[string]bool{}
	for s := range i18n.English {
		known[s] = true
	}
	src, err := os.ReadFile(filepath.Join("..", "i18n", "catalog.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range slash.Everyday {
		if !known[e.Short] {
			t.Errorf("%q is not in the catalogue", e.Short)
		}
		// Once in the key set and once, as a key, in each locale.
		if n := strings.Count(string(src), `"`+e.Short+`"`); n < len(i18n.Locales()) {
			t.Errorf("%q appears %d times for %d locales", e.Short, n, len(i18n.Locales()))
		}
	}
}

// A word that is no command's name offers the commands it is about, and
// enter shows the choice before anything runs.
func TestSlashFindsByMeaning(t *testing.T) {
	h := newHarness(t)
	for typed, want := range map[string]string{"/errors": "/lsp", "/steps": "/trajectory", "/revert": "/undo"} {
		h.m.input.SetValue(typed)
		if got := names(h.m.completions()); len(got) == 0 || !slices.Contains(got[:min(3, len(got))], want) {
			t.Errorf("%s = %v, want %s near the top", typed, got, want)
		}
	}
	h.m.input.SetValue("/errors")
	want := h.m.completions()[0].name
	h.update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := strings.TrimSpace(h.m.input.Value()); got != want {
		t.Fatalf("enter left %q in the box, want %s waiting there", got, want)
	}
}
