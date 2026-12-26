package tui

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"

	"github.com/xmonader/janetcode/internal/llm"
)

// copyHarness answers one prompt with reply and records what reaches the
// clipboard.
func copyHarness(t *testing.T, reply string) (*harness, *[]string) {
	t.Helper()
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, reply), StopReason: llm.StopEndTurn})
	h.keys("say it")
	h.enter()
	h.pump(func() bool { return !h.m.turn.running })
	var got []string
	h.m.copyText = func(s string) error { got = append(got, s); return nil }
	return h, &got
}

func runCopy(h *harness, line string) {
	h.m.status = ""
	h.keys(line)
	h.enter()
}

const threeBlocks = "First:\n\n```go\nfmt.Println(1)\n```\n\nThen:\n\n~~~\nline a\nline b\n~~~\n\nAnd finally, indented in a list:\n\n1. run\n   ```sh\n   go test ./...\n   ```\n"

func TestCopyCodeBlock(t *testing.T) {
	h, got := copyHarness(t, threeBlocks)

	runCopy(h, "/copy code")
	if len(*got) != 1 || (*got)[0] != "go test ./..." {
		t.Fatalf("/copy code copied %q, want the last block", *got)
	}
	if h.m.status != "copied code block 3 of 3 (1 line)" {
		t.Fatalf("status = %q", h.m.status)
	}

	runCopy(h, "/copy code 2")
	if len(*got) != 2 || (*got)[1] != "line a\nline b" {
		t.Fatalf("/copy code 2 copied %q", *got)
	}
	if h.m.status != "copied code block 2 of 3 (2 lines)" {
		t.Fatalf("status = %q", h.m.status)
	}

	// Plain /copy is still the whole reply.
	runCopy(h, "/copy")
	if len(*got) != 3 || (*got)[2] != strings.TrimSpace(threeBlocks) {
		t.Fatalf("/copy copied %q", (*got)[len(*got)-1])
	}
}

func TestCopyCodeBlockRefusals(t *testing.T) {
	h, got := copyHarness(t, threeBlocks)
	for _, c := range []struct{ line, want string }{
		{"/copy code 4", "the last reply has 3 code blocks; /copy code takes 1 to 3"},
		{"/copy code 0", "usage: /copy [code [n] | all]"},
		{"/copy code two", "usage: /copy [code [n] | all]"},
		{"/copy code 1 2", "usage: /copy [code [n] | all]"},
		{"/copy everything", "usage: /copy [code [n] | all]"},
	} {
		runCopy(h, c.line)
		if !strings.Contains(plain(h.m.View()), c.want) {
			t.Fatalf("%s: view lacks %q:\n%s", c.line, c.want, plain(h.m.View()))
		}
		if len(*got) != 0 || h.m.status != "" {
			t.Fatalf("%s copied %q (status %q)", c.line, *got, h.m.status)
		}
	}
}

func TestCopyCodeWithoutBlocks(t *testing.T) {
	h, got := copyHarness(t, "no code here, only `inline`")
	runCopy(h, "/copy code")
	if !strings.Contains(plain(h.m.View()), "the last reply has no code blocks") || len(*got) != 0 {
		t.Fatalf("copied %q; view:\n%s", *got, plain(h.m.View()))
	}

	empty := newHarness(t)
	var copied bool
	empty.m.copyText = func(string) error { copied = true; return nil }
	runCopy(empty, "/copy code")
	if !strings.Contains(plain(empty.m.View()), "no assistant reply to copy a code block from") || copied {
		t.Fatalf("copied %v; view:\n%s", copied, plain(empty.m.View()))
	}
}

// With no clipboard helper and no terminal to send OSC 52 to, the block
// is shown so it can still be selected, and the status does not claim a
// copy.
func TestCopyCodeClipboardUnavailable(t *testing.T) {
	if term.IsTerminal(int(os.Stderr.Fd())) {
		t.Skip("stderr is a terminal: OSC 52 would take the text")
	}
	h, _ := copyHarness(t, threeBlocks)
	h.m.copyText = func(string) error { return errors.New("no clipboard helper found") }
	runCopy(h, "/copy code 1")
	view := plain(h.m.View())
	if !strings.Contains(view, "copy (clipboard unavailable): no clipboard helper found") || !strings.Contains(view, "fmt.Println(1)") {
		t.Fatalf("view:\n%s", view)
	}
	if h.m.status != "" {
		t.Fatalf("status = %q", h.m.status)
	}
}

func TestConversationMarkdown(t *testing.T) {
	cwd := t.TempDir()
	msgs := []llm.Message{
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockText, Text: "fix the failing test"},
			{Type: llm.BlockText, Text: "skill body the user never typed", Synthetic: true},
			{Type: llm.BlockText, Text: "<skill name=\"go\" source=\"x\">\nbody\n</skill>"},
			{Type: llm.BlockText, Text: "<hook-context>\nnote\n</hook-context>"},
			{Type: llm.BlockText, Text: "[repository map: 3 files]\nmain.go"},
		}},
		{Role: llm.RoleAssistant, Blocks: []llm.Block{
			{Type: llm.BlockThinking, Text: "private reasoning"},
			{Type: llm.BlockText, Text: "Running the tests."},
			{Type: llm.BlockToolUse, ID: "1", Name: "bash", Input: []byte(`{"command":"go test ./..."}`)},
			{Type: llm.BlockToolUse, ID: "2", Name: "mcp__svc__call", Input: []byte(`{"api_key":"hunter2-secret-value"}`)},
		}},
		{Role: llm.RoleUser, Blocks: []llm.Block{
			{Type: llm.BlockToolResult, ToolUseID: "1", Text: "FAIL TestX tool output"},
		}},
		llm.HarnessMessage(llm.RoleUser, "[goal round 2] keep going"),
		{Role: llm.RoleAssistant, Blocks: []llm.Block{{Type: llm.BlockText, Text: "Fixed:\n\n```go\nx := 1\n```"}}},
		{Role: llm.RoleUser, Blocks: []llm.Block{{Type: llm.BlockText, Text: "thanks"}, {Type: llm.BlockImage, MediaType: "image/png", Data: "AAAA"}}},
	}
	md, prompts := conversationMarkdown(msgs, cwd)
	want := "## User\n\nfix the failing test\n\n" +
		"## Assistant\n\nRunning the tests.\n\n- bash: go test ./...\n\n- mcp__svc__call: {api_key}\n\nFixed:\n\n```go\nx := 1\n```\n\n" +
		"## User\n\nthanks\n\n*(image attached)*\n"
	if md != want || prompts != 2 {
		t.Fatalf("prompts %d, markdown:\n%s\nwant:\n%s", prompts, md, want)
	}

	if md, n := conversationMarkdown([]llm.Message{llm.HarnessMessage(llm.RoleUser, "[compacted]")}, cwd); md != "" || n != 0 {
		t.Fatalf("harness-only conversation = %q, %d", md, n)
	}
}

func TestCopyAll(t *testing.T) {
	key := "sk-ant-" + strings.Repeat("a1B2", 8)
	h := newHarness(t, &llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "Here:\n\n```sh\necho ok\n```"), StopReason: llm.StopEndTurn})
	h.keys("use the key " + key + " please")
	h.enter()
	h.choose(2) // held for the key in it: send as is, so copying has it to redact
	h.pump(func() bool { return !h.m.turn.running })
	var got []string
	h.m.copyText = func(s string) error { got = append(got, s); return nil }

	runCopy(h, "/copy all")
	if len(got) != 1 {
		t.Fatalf("copied %d times; view:\n%s", len(got), plain(h.m.View()))
	}
	if strings.Contains(got[0], key) || !strings.Contains(got[0], "use the key [redacted] please") {
		t.Fatalf("the key was not redacted:\n%s", got[0])
	}
	if !strings.Contains(got[0], "## Assistant\n\nHere:\n\n```sh\necho ok\n```") {
		t.Fatalf("copy lacks the reply:\n%s", got[0])
	}
	if want := "copied the conversation (1 prompt, 11 lines), 1 secret redacted"; h.m.status != want {
		t.Fatalf("status = %q, want %q", h.m.status, want)
	}

	runCopy(h, "/copy all now")
	if len(got) != 1 || !strings.Contains(plain(h.m.View()), copyUsage) {
		t.Fatalf("/copy all now copied; view:\n%s", plain(h.m.View()))
	}

	empty := newHarness(t)
	empty.m.copyText = func(s string) error { got = append(got, s); return nil }
	runCopy(empty, "/copy all")
	if len(got) != 1 || !strings.Contains(plain(empty.m.View()), "no conversation to copy yet") {
		t.Fatalf("empty /copy all copied; view:\n%s", plain(empty.m.View()))
	}
}

// A refused copy right after a good one left "copied code block 2 of 2"
// in the status beside the refusal.
func TestRefusedCopyClearsTheLastCopiedNote(t *testing.T) {
	h, _ := copyHarness(t, threeBlocks)
	runCopy(h, "/copy code 2")
	if !strings.HasPrefix(h.m.status, "copied") {
		t.Fatalf("status = %q", h.m.status)
	}
	h.keys("/copy code 9")
	h.enter()
	if h.m.status != "" {
		t.Fatalf("status after a refused copy = %q", h.m.status)
	}

	empty := newHarness(t)
	empty.m.status = "copied code block 2 of 2 (1 line)"
	empty.update(altY)
	if empty.m.status != "" {
		t.Fatalf("status after a refused alt+y = %q", empty.m.status)
	}
}

var altY = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}, Alt: true}

func TestAltYCopiesTheLastCodeBlock(t *testing.T) {
	h, got := copyHarness(t, threeBlocks)
	h.keys("half a prompt")
	h.update(altY)
	if len(*got) != 1 || (*got)[0] != "go test ./..." {
		t.Fatalf("alt+y copied %q", *got)
	}
	if h.m.status != "copied code block 3 of 3 (1 line)" {
		t.Fatalf("status = %q", h.m.status)
	}
	if v := h.m.input.Value(); v != "half a prompt" {
		t.Fatalf("alt+y changed the prompt: %q", v)
	}

	none := newHarness(t)
	var copied bool
	none.m.copyText = func(string) error { copied = true; return nil }
	none.update(altY)
	if copied || !strings.Contains(plain(none.m.View()), "no assistant reply to copy a code block from") {
		t.Fatalf("alt+y with no reply copied %v; view:\n%s", copied, plain(none.m.View()))
	}
}

// The key goes through the keymap like every other: moved, the old key
// does nothing, and /help names the key it has now.
func TestCopyCodeKeyRebinds(t *testing.T) {
	h := harnessWithKeys(t, `{"copy_code": "f4"}`, false)
	h.m.copyText = func(string) error { t.Fatal("copied with no reply"); return nil }
	h.update(altY)
	if strings.Contains(plain(h.m.View()), "no assistant reply to copy a code block from") {
		t.Fatalf("alt+y still runs copy_code after it moved:\n%s", plain(h.m.View()))
	}
	h.update(tea.KeyMsg{Type: tea.KeyF4})
	if !strings.Contains(plain(h.m.View()), "no assistant reply to copy a code block from") {
		t.Fatalf("f4 does not run copy_code:\n%s", plain(h.m.View()))
	}
	if full := strings.Join(strings.Fields(h.m.helpText()), " "); !strings.Contains(full, "f4 copies the last code block") || strings.Contains(full, "alt+y") {
		t.Fatalf("/help all does not name f4 for /copy:\n%s", full)
	}

	unbound := harnessWithKeys(t, `{"copy_code": ""}`, false)
	if full := unbound.m.helpText(); strings.Contains(full, "copies the last code block") {
		t.Fatalf("/help all names a key copy_code does not have:\n%s", full)
	}
}
