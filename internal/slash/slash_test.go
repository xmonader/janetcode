package slash

import (
	"strings"
	"testing"
)

// TestIdleFlags checks that Commands carries Idle exactly for the
// commands idleOnly names, from the moment the package is initialised.
func TestIdleFlags(t *testing.T) {
	idle := map[string]bool{}
	for _, n := range idleOnly {
		idle[n] = true
	}
	seen := 0
	for _, c := range Commands {
		if c.Idle != idle[c.Name] {
			t.Errorf("%s: Idle = %v, want %v", c.Name, c.Idle, idle[c.Name])
		}
		if c.Idle {
			seen++
		}
	}
	if seen == 0 {
		t.Fatal("no command is idle-only")
	}
	if c, ok := Lookup("/compact"); !ok || !c.Idle {
		t.Errorf("/compact must wait for the turn: %+v", c)
	}
	if c, ok := Lookup("/help"); !ok || c.Idle {
		t.Errorf("/help must run mid-turn: %+v", c)
	}
}

// The shared descriptions are also the web UI's, which has none of the
// terminal's keys: a key the terminal binds is named only in KeyHelp.
func TestSharedHelpNamesNoTerminalKey(t *testing.T) {
	for _, c := range Commands {
		for _, k := range []string{"alt+e", "ctrl+o", "esc esc", "; tab accepts"} {
			if strings.Contains(c.Help, k) {
				t.Errorf("%s help names %q; put that clause in KeyHelp", c.Name, k)
			}
		}
	}
}

// The everyday list is what a bare "/" and /help show: its names are
// real commands, not aliases, each once, and its descriptions fit a menu
// row on 80 columns.
func TestEverydayCommands(t *testing.T) {
	want := strings.Fields("/model /plan /undo /diff /review /commit /jobs /clear /resume /compact /context /usage /fork /copy /auto /yolo /permissions /connect /effort /settings /mcp /theme /init /help /quit")
	if len(Everyday) != len(want) {
		t.Fatalf("%d everyday commands, want %d", len(Everyday), len(want))
	}
	for i, e := range Everyday {
		if e.Name != want[i] {
			t.Errorf("Everyday[%d] = %s, want %s", i, e.Name, want[i])
		}
		c, ok := Lookup(e.Name)
		if !ok || c.Rank != i+1 || c.Short != e.Short {
			t.Errorf("%s: in the table as %+v", e.Name, c)
		}
		if n := len([]rune(e.Short)); n == 0 || n > 46 {
			t.Errorf("%s: description is %d characters: %q", e.Name, n, e.Short)
		}
	}
}
