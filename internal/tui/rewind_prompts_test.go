package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
)

// twoWrites is a session of two turns, each writing a file.
func twoWrites(t *testing.T) *harness {
	t.Helper()
	write := func(id, path string) *llm.Response {
		return &llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "write_file", Input: []byte(`{"path":"` + path + `","content":"x\n"}`)}}}, StopReason: llm.StopToolUse}
	}
	done := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done"), StopReason: llm.StopEndTurn}
	h := newHarness(t, write("c1", "a.txt"), done, write("c2", "b.txt"), done)
	h.m.opts.Agent.AutoApprove = true
	for _, p := range []string{"write the first", "write the second"} {
		h.keys(p)
		h.enter()
		h.pump(func() bool { return !h.m.turn.running })
	}
	return h
}

func (h *harness) escEsc() {
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
}

// esc esc lists the prompts newest first; nothing is cut until the choice
// after it, and esc goes back out with the conversation as it was.
func TestEscEscListsPromptsAndEscChangesNothing(t *testing.T) {
	h := twoWrites(t)
	before := h.m.opts.Agent.MessageCount()
	h.escEsc()
	p := h.m.picker
	if p == nil || len(p.rows) != 3 || p.rows[0].cells[1] != "write the second" || p.rows[1].cells[1] != "write the first" || p.rows[2].name != checkpointsRow {
		t.Fatalf("list = %+v", p)
	}
	h.enter()
	if h.m.picker == nil || h.m.picker.title != "Rewind to before this prompt" || len(h.m.picker.rows) != 2 {
		t.Fatalf("choice = %+v", h.m.picker)
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.picker == nil || h.m.picker.title != "Edit an earlier prompt" {
		t.Fatalf("esc did not go back to the list: %+v", h.m.picker)
	}
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.picker != nil || h.m.input.Value() != "" || h.m.opts.Agent.MessageCount() != before {
		t.Fatalf("esc changed something: input %q, %d messages", h.m.input.Value(), h.m.opts.Agent.MessageCount())
	}
}

func TestRewindConversationOnlyPutsThePromptInTheComposer(t *testing.T) {
	h := twoWrites(t)
	events := h.m.opts.Session.EventCount()
	h.escEsc()
	h.enter()
	h.enter()
	if got := h.m.input.Value(); got != "write the second" {
		t.Fatalf("composer = %q", got)
	}
	left, _ := h.m.opts.Agent.RewindPrompts()
	if len(left) != 1 || left[0].Text != "write the first" {
		t.Fatalf("left = %+v", left)
	}
	if view := plain(h.m.View()); !strings.Contains(view, "write the first") {
		t.Fatalf("the kept conversation is not redrawn:\n%s", view)
	}
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "b.txt")); err != nil {
		t.Fatal("conversation only touched the files:", err)
	}
	// Append-only: the cut part is still on the log.
	if h.m.opts.Session.EventCount() <= events {
		t.Fatal("the session log was rewritten")
	}
}

func TestRewindConversationAndFiles(t *testing.T) {
	h := twoWrites(t)
	h.escEsc()
	h.enter()
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt survived: %v\n%s", err, plain(h.m.View()))
	}
	if _, err := os.Stat(filepath.Join(h.m.opts.Cwd, "a.txt")); err != nil {
		t.Fatal("a.txt did not survive:", err)
	}
	if got := h.m.input.Value(); got != "write the second" {
		t.Fatalf("composer = %q", got)
	}
	if left, _ := h.m.opts.Agent.RewindPrompts(); len(left) != 1 {
		t.Fatalf("left = %+v", left)
	}
}

// A file edited by hand since refuses the restore, and then nothing is cut.
func TestRewindKeepsTheConversationWhenFilesCannotGoBack(t *testing.T) {
	h := twoWrites(t)
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, "b.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.escEsc()
	h.enter()
	h.update(tea.KeyMsg{Type: tea.KeyDown})
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	left, _ := h.m.opts.Agent.RewindPrompts()
	if len(left) != 2 || h.m.input.Value() != "" {
		t.Fatalf("cut anyway: %+v, composer %q", left, h.m.input.Value())
	}
	if view := plain(h.m.View()); !strings.Contains(view, "was not cut") {
		t.Fatalf("no reason given:\n%s", view)
	}
}
