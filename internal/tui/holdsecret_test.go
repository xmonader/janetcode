package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/xmonader/janetcode/internal/llm"
	"github.com/xmonader/janetcode/internal/secret"
	"github.com/xmonader/janetcode/internal/shell"
)

// Assembled so that no credential shape sits in the source.
var heldKey = "ghp_" + strings.Repeat("z9Y8", 9)

func holdHarness(t *testing.T) *harness {
	t.Helper()
	t.Cleanup(func() { secret.Forget(); shell.ClearSessionSecrets() })
	ok := &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ok"), StopReason: llm.StopEndTurn}
	h := newHarness(t, ok, ok, ok)
	h.m.hist.load(h.m.opts.Session.Path(), h.m.opts.Cwd)
	h.m.hist.file = filepath.Join(t.TempDir(), "history.jsonl")
	h.m.hist.entries, h.m.hist.idx = nil, 0
	return h
}

// written is everything a message leaves behind: the prompt history, the
// session file and what the model is sent.
func written(t *testing.T, h *harness) string {
	t.Helper()
	var sb strings.Builder
	for _, p := range []string{h.m.hist.file, h.m.opts.Session.Path()} {
		data, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		sb.Write(data)
	}
	for _, msg := range h.m.opts.Agent.MessagesSnapshot() {
		for _, b := range msg.Blocks {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// choose moves to the nth option and takes it.
func (h *harness) choose(n int) {
	for range n {
		h.update(tea.KeyMsg{Type: tea.KeyDown})
	}
	h.enter()
}

func (h *harness) finish() {
	h.pump(func() bool { return !h.m.turn.running })
}

func assertHeld(t *testing.T, h *harness) {
	t.Helper()
	if h.m.mode() != modeHold || h.m.turn.running {
		t.Fatalf("not held: mode=%s running=%v", h.m.mode(), h.m.turn.running)
	}
	view := plain(h.m.View())
	if strings.Contains(view, heldKey) || !strings.Contains(view, "a GitHub token") {
		t.Fatalf("warning:\n%s", view)
	}
	if strings.Contains(written(t, h), heldKey) {
		t.Fatal("the held message was written down before the user decided")
	}
}

func TestHoldSecretChoices(t *testing.T) {
	for _, c := range []struct {
		name string
		n    int
		want string
	}{
		{"private", 0, "push with $JANETCODE_SECRET_GITHUB_TOKEN please"},
		{"redacted", 1, "push with [redacted] please"},
		{"as is", 2, "push with " + heldKey + " please"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := holdHarness(t)
			h.typed("push with " + heldKey + " please")
			h.enter()
			assertHeld(t, h)
			h.choose(c.n)
			h.finish()
			got := written(t, h)
			if !strings.Contains(got, c.want) {
				t.Fatalf("want %q in %q", c.want, got)
			}
			if c.n < 2 && strings.Contains(got, heldKey) {
				t.Fatalf("the value got through: %q", got)
			}
			env := strings.Join(shell.SessionSecrets(), ",")
			if want := c.n == 0; strings.Contains(env, "JANETCODE_SECRET_GITHUB_TOKEN="+heldKey) != want {
				t.Fatalf("session secrets = %q", env)
			}
		})
	}
}

func TestHoldSecretEditGivesTheDraftBack(t *testing.T) {
	h := holdHarness(t)
	h.typed("use " + heldKey)
	h.enter()
	h.update(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.holding != nil || h.m.input.Value() != "use "+heldKey || h.m.turn.running {
		t.Fatalf("after esc: input=%q running=%v", h.m.input.Value(), h.m.turn.running)
	}
	if written(t, h) != "" {
		t.Fatalf("written: %q", written(t, h))
	}
}

// A paste chip hides its text from the screen, not from the scan, and a
// paste into the question answers nothing.
func TestHoldSecretInAPasteChip(t *testing.T) {
	h := holdHarness(t)
	paste := strings.Repeat("log line\n", 20) + "token " + heldKey + "\n" + strings.Repeat("more\n", 5)
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(paste), Paste: true})
	if strings.Contains(h.m.input.Value(), heldKey) {
		t.Fatal("expected a chip")
	}
	h.enter()
	assertHeld(t, h)
	h.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("\n\n"), Paste: true})
	assertHeld(t, h)
	h.choose(1)
	h.finish()
	got := written(t, h)
	if strings.Contains(got, heldKey) || !strings.Contains(got, "token [redacted]") {
		t.Fatalf("got %q", got)
	}
}

func TestHoldSecretInAnAttachedFile(t *testing.T) {
	h := holdHarness(t)
	if err := os.WriteFile(filepath.Join(h.m.opts.Cwd, "notes.txt"), []byte("key: "+heldKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.typed("read @notes.txt for me")
	h.enter() // takes the @ completion or sends
	if h.m.holding == nil {
		h.enter()
	}
	assertHeld(t, h)
	h.choose(1)
	h.finish()
	got := written(t, h)
	if strings.Contains(got, heldKey) || !strings.Contains(got, "key: [redacted]") {
		t.Fatalf("got %q", got)
	}
}

func TestHoldSecretQueuedAndSteered(t *testing.T) {
	h := holdHarness(t)
	h.m.startTurn("thinking")
	h.typed("then use " + heldKey)
	h.enter()
	if h.m.mode() != modeHold || len(h.m.turn.queued) != 0 {
		t.Fatalf("queued without asking: %q", h.m.turn.queued)
	}
	h.choose(1)
	if len(h.m.turn.queued) != 1 || h.m.turn.queued[0] != "then use [redacted]" {
		t.Fatalf("queued = %q", h.m.turn.queued)
	}
	h.typed("now use " + heldKey)
	h.update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if h.m.mode() != modeHold || len(h.m.turn.steering) != 0 {
		t.Fatalf("steered without asking: %q", h.m.turn.steering)
	}
	h.choose(1)
	if len(h.m.turn.steering) != 1 || h.m.turn.steering[0] != "now use [redacted]" {
		t.Fatalf("steering = %q", h.m.turn.steering)
	}
	if strings.Contains(written(t, h), heldKey) {
		t.Fatal("value written down")
	}
}

func TestHoldSecretInCommandArguments(t *testing.T) {
	for _, line := range []string{"/plan rotate " + heldKey, "!echo " + heldKey} {
		h := holdHarness(t)
		h.typed(line)
		h.enter()
		assertHeld(t, h)
		h.update(tea.KeyMsg{Type: tea.KeyEsc})
		if h.m.input.Value() != line {
			t.Fatalf("draft = %q", h.m.input.Value())
		}
	}
}

// A "!" command runs as typed; what the model and the history get of it
// does not hold the value.
func TestHoldSecretShellLine(t *testing.T) {
	h := holdHarness(t)
	h.typed("!echo " + heldKey)
	h.enter()
	h.choose(0)
	h.finish()
	got := written(t, h)
	if strings.Contains(got, heldKey) || !strings.Contains(got, "$ echo $JANETCODE_SECRET_GITHUB_TOKEN") {
		t.Fatalf("got %q", got)
	}
}

func TestOrdinaryMessagesAreNotHeld(t *testing.T) {
	h := holdHarness(t)
	h.typed("rename SORT_KEY=created_at in the task-runner")
	h.enter()
	if h.m.holding != nil || !h.m.turn.running {
		t.Fatal("held an ordinary message")
	}
	h.finish()
}

// A key kept out of the message stays out: undo does not bring back what
// was typed before the choice.
func TestUndoDoesNotBringBackAHeldSecret(t *testing.T) {
	h := holdHarness(t)
	h.keys("deploy with " + heldKey)
	h.enter()
	assertHeld(t, h)
	h.choose(0)
	h.finish()
	for range 5 {
		h.update(tea.KeyMsg{Type: tea.KeyCtrlUnderscore})
	}
	if v := h.m.input.Value(); strings.Contains(v, heldKey) {
		t.Fatal("undo put the key back into the prompt")
	}
}
