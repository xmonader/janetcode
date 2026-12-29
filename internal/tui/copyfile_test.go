package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/xmonader/janetcode/internal/llm"
)

func TestCopyAnEarlierReplyAndWriteOneToAFile(t *testing.T) {
	say := func(s string) *llm.Response {
		return &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, s), StopReason: llm.StopEndTurn}
	}
	h := newHarness(t, say("first answer"), say("second answer"))
	h.update(tea.WindowSizeMsg{Width: 240, Height: 40}) // so a long temporary path does not wrap the messages
	var got []string
	h.m.copyText = func(s string) error { got = append(got, s); return nil }
	for _, q := range []string{"one", "two"} {
		h.keys(q)
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
	}

	runCopy(h, "/copy 2")
	runCopy(h, "/copy 1")
	if strings.Join(got, "|") != "first answer|second answer" {
		t.Fatalf("copied %q", got)
	}
	runCopy(h, "/copy 3")
	if len(got) != 2 || !strings.Contains(plain(h.m.View()), "takes 1 to 2") {
		t.Fatalf("copied %q\n%s", got, plain(h.m.View()))
	}

	path := filepath.Join(h.m.opts.Cwd, "notes", "out.md")
	runCopy(h, "/copy notes/out.md")
	if data, err := os.ReadFile(path); err != nil || string(data) != "second answer\n" {
		t.Fatalf("file = %q, %v", data, err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCopy(h, "/copy notes/out.md")
	if data, _ := os.ReadFile(path); string(data) != "mine" {
		t.Fatalf("an existing file was overwritten: %q", data)
	}
	if view := plain(h.m.View()); !strings.Contains(view, "already exists") {
		t.Errorf("nothing said so:\n%s", view)
	}

	// A mistyped word is not a file name.
	runCopy(h, "/copy al")
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "al")); err == nil {
		t.Error("/copy al wrote a file")
	}
}
