package tui

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/xmonader/janetcode/internal/agent"
)

// proposalHarness puts up the prompt for an edit_file call on a.txt that
// would turn "beta" into "BETA", with $VISUAL set to a script whose body
// is given, and records each file the editor was handed (as it was handed
// over) in seen.
func proposalHarness(t *testing.T, editorBody string) (h *harness, reply chan verdict, seen *[]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "ed.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+editorBody+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", script)
	h = newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 120, Height: 30})
	var got []string
	h.m.runEditor = func(c *exec.Cmd, fn tea.ExecCallback) tea.Cmd {
		data, _ := os.ReadFile(c.Args[len(c.Args)-1])
		got = append(got, string(data))
		err := c.Run()
		return func() tea.Msg { return fn(err) }
	}
	h.m.startTurn("thinking")
	call := agent.ToolCall{ID: "e1", Name: "edit_file", Input: json.RawMessage(`{"path":"a.txt","old_string":"beta","new_string":"BETA"}`),
		Preview:  "--- a.txt\n+++ a.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+BETA\n",
		Proposal: &agent.Proposal{Path: filepath.Join(h.m.opts.Cwd, "a.txt"), Before: "alpha\nbeta\n", After: "alpha\nBETA\n"}}
	h.m.transcript.apply(agent.Event{Kind: agent.EvToolStart, Call: &call})
	reply = make(chan verdict, 1)
	h.update(permissionMsg{ctx: context.Background(), call: call, reply: reply})
	return h, reply, &got
}

// TestEditTheProposalBeforeApproving: e hands the proposed file to the
// editor; what is saved becomes the diff on offer, the prompt stays up,
// and y approves the user's version, which goes back to the agent.
func TestEditTheProposalBeforeApproving(t *testing.T) {
	h, reply, seen := proposalHarness(t, `printf 'alpha\nmine\n' > "$1"`)
	if v := plain(h.m.View()); !strings.Contains(v, "Edit it first") {
		t.Fatalf("the prompt does not offer e:\n%s", v)
	}
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if len(*seen) != 1 || (*seen)[0] != "alpha\nBETA\n" {
		t.Fatalf("the editor was handed %q, want the file as the call would leave it", *seen)
	}
	if h.m.pending == nil || len(reply) != 0 {
		t.Fatal("editing answered the prompt")
	}
	e := h.m.transcript.findTool("e1")
	if e == nil || !strings.Contains(e.call.Preview, "+mine") || strings.Contains(e.call.Preview, "+BETA") {
		t.Fatalf("the diff on offer is not the user's: %+v", e)
	}
	if !strings.Contains(h.m.status, "your version is on offer") {
		t.Fatalf("status = %q", h.m.status)
	}

	// e again edits the user's version, not the model's.
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if len(*seen) != 2 || (*seen)[1] != "alpha\nmine\n" {
		t.Fatalf("the second edit was handed %q", *seen)
	}

	h.keys("y")
	v := <-reply
	if v.d != agent.Allow || v.edited == nil || *v.edited != "alpha\nmine\n" {
		t.Fatalf("verdict = %+v, want allow with the user's version", v)
	}
}

// TestEditTheProposalNothingToTake: an editor that changes nothing, fails,
// or saves the file as it already is leaves the change on offer as it was
// and says so; approving then sends no edit.
func TestEditTheProposalNothingToTake(t *testing.T) {
	for name, tc := range map[string]struct{ body, status, after string }{
		"unchanged":      {`:`, "no change in the editor", ""},
		"newline only":   {`printf "\\n" >> "$1"`, "no change in the editor", "alpha\nBETA"},
		"editor fails":   {`echo junk > "$1"; exit 3`, "editor:", ""},
		"back to before": {`printf 'alpha\nbeta\n' > "$1"`, "leaves the file as it is", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, reply, _ := proposalHarness(t, tc.body)
			if tc.after != "" {
				// A proposal with no final newline, which the editor adds.
				h.m.pending.call.Proposal.After = tc.after
			}
			h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
			if !strings.Contains(h.m.status, tc.status) {
				t.Fatalf("status = %q, want %q", h.m.status, tc.status)
			}
			if h.m.pending == nil || h.m.pending.edited != nil {
				t.Fatalf("pending = %+v", h.m.pending)
			}
			if e := h.m.transcript.findTool("e1"); !strings.Contains(e.call.Preview, "+BETA") {
				t.Fatalf("the model's diff was replaced: %q", e.call.Preview)
			}
			h.keys("y")
			if v := <-reply; v.d != agent.Allow || v.edited != nil {
				t.Fatalf("verdict = %+v", v)
			}
		})
	}
}

// TestEditTheProposalThenDeny: n after an edit refuses the call; the
// user's version does not travel with a denial.
func TestEditTheProposalThenDeny(t *testing.T) {
	h, reply, _ := proposalHarness(t, `printf 'mine\n' > "$1"`)
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if v := <-reply; v.d != agent.Deny || v.edited != nil {
		t.Fatalf("verdict = %+v", v)
	}
}

// TestEditTheProposalAfterThePromptClosed: an edit coming back for a
// prompt that was answered meanwhile is dropped, with a note, and does not
// touch the prompt now on screen.
func TestEditTheProposalAfterThePromptClosed(t *testing.T) {
	h, _, _ := proposalHarness(t, `:`)
	f, _ := os.CreateTemp(t.TempDir(), "p")
	f.WriteString("stale\n")
	f.Close()
	h.update(proposalEditedMsg{reply: make(chan verdict, 1), path: f.Name()})
	if h.m.pending.edited != nil || !strings.Contains(h.m.status, "not used") {
		t.Fatalf("a stale edit was taken: status %q", h.m.status)
	}
	if _, err := os.Stat(f.Name()); !os.IsNotExist(err) {
		t.Fatal("the temp file was left behind")
	}
}

// TestEditNotOfferedWithoutAProposal: a call the agent attached no
// proposed file to (bash, or a front-end that cannot take an edit) has no
// e on its key line, and e does nothing.
func TestEditNotOfferedWithoutAProposal(t *testing.T) {
	h := newHarness(t)
	h.update(tea.WindowSizeMsg{Width: 120, Height: 30})
	ran := false
	h.m.runEditor = func(*exec.Cmd, tea.ExecCallback) tea.Cmd { ran = true; return nil }
	h.m.startTurn("thinking")
	reply := make(chan verdict, 1)
	h.update(permissionMsg{call: agent.ToolCall{ID: "b1", Name: "bash", Input: json.RawMessage(`{"command":"rm x"}`)}, reply: reply})
	if v := plain(h.m.View()); strings.Contains(v, "Edit it first") {
		t.Fatalf("e offered for bash:\n%s", v)
	}
	h.keys("e")
	if ran || h.m.pending == nil || len(reply) != 0 {
		t.Fatalf("e did something at a bash prompt: ran=%v", ran)
	}
}

// TestEditKeyLineFits: with e on offer the key line still fits the box at
// every width, and keeps e as long as the keys alone fit.
func TestEditKeyLineFits(t *testing.T) {
	h, _, _ := proposalHarness(t, `:`)
	for _, w := range []int{30, 40, 60, 80, 100, 200} {
		h.m.width = w
		line := plain(h.m.pendingKeys())
		if lipgloss.Width(line) > w-8 {
			t.Fatalf("width %d: %d cols: %q", w, lipgloss.Width(line), line)
		}
		if !slices.Contains(strings.Fields(line), "e") {
			t.Fatalf("width %d: e dropped: %q", w, line)
		}
	}
}

// TestEditBackToTheModelsVersion: a second edit that lands on exactly what
// the model proposed puts the model's change back on offer, and the agent
// is not told the user edited it.
func TestEditBackToTheModelsVersion(t *testing.T) {
	h, reply, _ := proposalHarness(t, `printf 'alpha\nmine\n' > "$1"`)
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if h.m.pending.edited == nil {
		t.Fatal("the first edit was not taken")
	}
	t.Setenv("VISUAL", writeEditor(t, `printf 'alpha\nBETA\n' > "$1"`))
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if h.m.pending.edited != nil || !strings.Contains(h.m.status, "back to the model's version") {
		t.Fatalf("edited = %v, status %q", h.m.pending.edited, h.m.status)
	}
	if e := h.m.transcript.findTool("e1"); !strings.Contains(e.call.Preview, "+BETA") {
		t.Fatalf("the model's diff is not back: %q", e.call.Preview)
	}
	h.keys("y")
	if v := <-reply; v.edited != nil {
		t.Fatalf("verdict carries an edit: %q", *v.edited)
	}
}

// TestEditAfterTheTurnWasCancelled: an edit coming back to a prompt whose
// turn was cancelled while the editor was open is not taken.
func TestEditAfterTheTurnWasCancelled(t *testing.T) {
	h, _, _ := proposalHarness(t, `printf 'mine\n' > "$1"`)
	ctx, cancel := context.WithCancel(context.Background())
	h.m.pending.ctx = ctx
	cancel()
	h.updateCmd(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if h.m.pending != nil && h.m.pending.edited != nil {
		t.Fatal("an edit was taken into a cancelled turn's prompt")
	}
	if !strings.Contains(h.m.status, "turn ended") {
		t.Fatalf("status = %q", h.m.status)
	}
}

// writeEditor writes a fake editor script and returns its path.
func writeEditor(t *testing.T, body string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "ed.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// A click on "Edit it first" edits the proposal. The key line gave e no zone of
// its own, so its words fell inside the "r save" zone before it, and the
// click saved a permanent allow rule instead of opening the editor.
func TestClickOnEditOpensTheEditorNotARule(t *testing.T) {
	h, reply, seen := proposalHarness(t, `printf 'alpha\nmine\n' > "$1"`)
	h.m.pending.shownAt = time.Now().Add(-time.Second)
	x, y := onScreen(t, h, "Edit it first")
	h.runCmd(click(h, x+2, y)) // on "edit"
	if len(reply) != 0 {
		t.Fatalf("the click answered the prompt: %+v", <-reply)
	}
	if len(*seen) != 1 {
		t.Fatalf("the click did not open the editor (editor runs: %d, status %q)", len(*seen), h.m.status)
	}
}
